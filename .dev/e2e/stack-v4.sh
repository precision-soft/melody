#!/usr/bin/env bash

# Stack-level e2e checks of the fourth major: what only shows when the v4 example runs as its own processes
# against the compose backends — the supervised application in dev-v4 and its command binary run beside it.
#
#   ./dc up:all            # bring the backends up first
#   .dev/e2e/stack-v4.sh   # every check
#
# Checks:
#   - V4 LOGIN FAILURE   a refused password on the supervised v4 example writes the security login failure line,
#                        read out of band from its journal and tied to the 401 by its request id
#   - V4 PARAMETERS      debug:parameters marks and redacts each of the example's ten credentials, no raw value
#                        of its .env reaches the dump, and an ordinary parameter still prints in clear
#   - V4 ROLE GRANT      example:grant:role widens the row through the atomic door, audited under the run's process
#                        id; a session opened before carries the role, and a password changed behind it closes it
#   - V4 DATABASE RESET  example:db:reset refuses without --force, and with it restores the nine tables, the trail
#                        as one transaction of the run, the four nomenclatures and the role the grant widened, and
#                        a bearer jwt minted before it is refused after it
#   - V4 TWO-FACTOR      the active and the pending enrollment each cascade with their account, read out of
#     RELEASE            information_schema on the schema the reset applied
#   - V4 DEBUG           the dev-registered family answers from the v4 example: the stamped versions, the described
#                        container and pipeline, a --build sweep with no failure, the teardown edge of the hub and
#                        the logger, the router's flags, the route manifest by zone and the static exclusions
#   - V4 STATIC RANGE    the built-in file server answers a single range, a multipart set, a 416 and If-Range, and a
#                        range over a precompressed .gz sibling is a range of the sibling's bytes
#   - V4 BOOT            a built binary beside its own .env: the runtime mode flag, the .env artifacts and their
#                        grammar, the committed secrets refused outside development, the refused MELODY_HTTP_ADDRESS,
#                        the short jwt secret, the public-metrics warning, the journal and the session file
#   - V4 OPERATIONS      the command families run as their own processes beside the supervised example: the
#                        exclusive command and the process role, cron (template, generate, the in-process runner and
#                        its flags), lazy resolution, the outbox relay and its lease, the async message bus, the
#                        bulk encryption on a real enrollment, wiring and openapi generation, the optional env key
#   - V4 DATA            the db:* family and its lock, schema drift, cache clear, the platform check under its lock,
#                        the mailer, the exchange rates and the reading archive
#   - V4 SHUTDOWN        built binaries beside their own .env: one SIGINT, the mysql handles closed on exit, the
#                        trace flushed by the teardown and named by the route's pattern, the teardown budget and the
#                        http shutdown timeout with the refusals that bound them
#   - V4 UPGRADE         a session file the third major's own FileStorage wrote is read by a built v4 binary: the
#                        session it carries stays signed in, the file is rewritten marked and one read warning
#                        names its kind
#
# The checks run inside the dev container, through the helpers in common.sh; the supervised v4 example answers
# at EXAMPLE_V4_BASE_URL over compose DNS and writes its journal under v4/.example/var, which both containers mount.

set -euo pipefail
IFS=$'\n\t'

SCRIPT_DIRECTORY_STRING="$(cd -P "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

. "${SCRIPT_DIRECTORY_STRING}/common.sh"

acquire_validation_lock

e2e_require_dev_service

# the number of checks a complete run executes, asserted by finish_checks at the end: deleting a check block
# otherwise still ends green, with the run doing less
EXPECTED_CHECK_COUNT_INTEGER=211
readonly EXPECTED_CHECK_COUNT_INTEGER

V4_EXAMPLE_DIRECTORY_STRING="$(e2e_example_directory 4)"

# the sections count and read journal lines across the run; a rotation between two reads would move them into a
# generation, so the run postpones every rotation of the example's journal until it ends
e2e_hold_v4_journal_rotation
trap e2e_release_v4_journal_rotation EXIT
V4_EXAMPLE_ENV_LOCAL_PATH_STRING="${V4_EXAMPLE_DIRECTORY_STRING}/.env.local"

info "stack checks drive the v4 example application: ${V4_EXAMPLE_DIRECTORY_STRING}, served at ${EXAMPLE_V4_BASE_URL}"

# ---------------------------------------------------------------------------------------------------
# V4 LOGIN FAILURE JOURNAL — a refused password on the supervised example reaches the security journal
# ---------------------------------------------------------------------------------------------------

check_section_start "V4 LOGIN FAILURE JOURNAL" "${TAG_VALIDATE}" "e2e"

# the firewall's sign-in door raises security.login.failure; the line is read out of band from the journal the
# supervised application writes, tied to this request by the id its access line carries beside a user agent no
# other client sends
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "LOG_PATH=var/log/dev.log
    USER_AGENT=e2e-v4-login-failure-\$\$-\$(date +%s%N)
    wget -q -O /dev/null -U \"\${USER_AGENT}\" --header 'Accept: application/json' --header 'Content-Type: application/json' --post-data '{\"username\":\"e2e-login-failure-probe\",\"password\":\"e2e-wrong-password\"}' ${EXAMPLE_V4_BASE_URL}/login/check/ 2>/tmp/example-v4-login-failure.log
    grep -o 'HTTP/[0-9.]* [0-9]*' /tmp/example-v4-login-failure.log | tail -1 | sed 's/^.* /response_status=/'
    sleep 1
    REQUEST_ID=\$(tail -n 4000 \"\${LOG_PATH}\" | grep '\"message\":\"request completed\"' | grep \"\\\"userAgent\\\":\\\"\${USER_AGENT}\\\"\" | grep -o '\"requestId\":\"[^\"]*\"' | tail -1 | sed 's/^\"requestId\":\"//; s/\"\$//')
    echo \"access_request_id=\${REQUEST_ID}\"
    if [ -n \"\${REQUEST_ID}\" ]; then
        tail -n 4000 \"\${LOG_PATH}\" | grep '\"message\":\"security login failure\"' | grep \"\${REQUEST_ID}\" | tail -1 | sed 's/^/journal_line=/'
    fi
    rm -f /tmp/example-v4-login-failure.log"
V4_LOGIN_FAILURE_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

printf '%s\n' "${V4_LOGIN_FAILURE_OUTPUT_STRING}"

V4_LOGIN_FAILURE_REQUEST_ID_STRING="$(printf '%s' "${V4_LOGIN_FAILURE_OUTPUT_STRING}" | grep -o '^access_request_id=.*' | head -1 | sed 's/^access_request_id=//' || true)"
V4_LOGIN_FAILURE_JOURNAL_LINE_STRING="$(printf '%s' "${V4_LOGIN_FAILURE_OUTPUT_STRING}" | grep -o '^journal_line=.*' | head -1 | sed 's/^journal_line=//' || true)"

if grep -qx 'response_status=401' <<<"${V4_LOGIN_FAILURE_OUTPUT_STRING}" && [[ "" != "${V4_LOGIN_FAILURE_REQUEST_ID_STRING}" ]] && [[ "" != "${V4_LOGIN_FAILURE_JOURNAL_LINE_STRING}" ]]; then
    check_pass "a refused password on /login/check/ answered 401 and wrote a security login failure line under the request id its access line carries"
else
    check_fail "a refused password left no security login failure line for its request ($(printf '%s' "${V4_LOGIN_FAILURE_OUTPUT_STRING}" | tr '\n' ' '))"
fi

if [[ "" != "${V4_LOGIN_FAILURE_JOURNAL_LINE_STRING}" ]] \
    && grep -q '"path":"/login/check/"' <<<"${V4_LOGIN_FAILURE_JOURNAL_LINE_STRING}" \
    && ! grep -q 'e2e-wrong-password\|e2e-login-failure-probe' <<<"${V4_LOGIN_FAILURE_JOURNAL_LINE_STRING}"; then
    check_pass "the journal line names the sign-in path and neither credential that was tried"
else
    check_fail "the journal line does not name the sign-in path or names a credential (${V4_LOGIN_FAILURE_JOURNAL_LINE_STRING:-<none>})"
fi

# the per-account sign-in budget on redis is given back by an accepted password: nine refused passwords and the right
# one leave the account ten refused passwords answered 401 again, where a budget kept would answer the tenth 429. The
# example's counters are cleared on the way in and out, so the address budget other sections count starts whole
clear_v4_rate_limit_counters() {
    docker_compose_no_log exec -T redis sh -c "redis-cli --scan --pattern 'melody-example-v4:rate_limiter:*' | xargs -r redis-cli DEL >/dev/null" </dev/null >/dev/null 2>&1 || true
}

clear_v4_rate_limit_counters
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "sign_in_status() {
        wget -q -S -O /dev/null --header='Content-Type: application/json' --post-data=\"{\\\"username\\\":\\\"\$1\\\",\\\"password\\\":\\\"\$2\\\"}\" --header='Accept: application/json' \"\${EXAMPLE_V4_BASE_URL}/login/check/\" 2>&1 | sed -n 's/^ *HTTP\/[0-9.]* \([0-9]*\).*/\1/p' | tail -1
    }
    BEFORE_COUNT=0
    for _ in \$(seq 1 9); do
        if [ \"401\" = \"\$(sign_in_status user wrong)\" ]; then BEFORE_COUNT=\$((BEFORE_COUNT + 1)); fi
    done
    echo \"budget_refused_before=\${BEFORE_COUNT}\"
    echo \"budget_accepted=\$(sign_in_status user user)\"
    AFTER_COUNT=0
    for _ in \$(seq 1 10); do
        if [ \"401\" = \"\$(sign_in_status user wrong)\" ]; then AFTER_COUNT=\$((AFTER_COUNT + 1)); fi
    done
    echo \"budget_refused_after=\${AFTER_COUNT}\""
V4_BUDGET_GIVE_BACK_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
clear_v4_rate_limit_counters

if grep -qx 'budget_refused_before=9' <<<"${V4_BUDGET_GIVE_BACK_STRING}" && grep -qx 'budget_accepted=200' <<<"${V4_BUDGET_GIVE_BACK_STRING}" && grep -qx 'budget_refused_after=10' <<<"${V4_BUDGET_GIVE_BACK_STRING}"; then
    check_pass "on redis an accepted password gives the account's sign-in budget back: nine refused, the right one 200, then ten more refused 401"
else
    check_fail "the accepted password did not give the redis sign-in budget back: ${V4_BUDGET_GIVE_BACK_STRING:0:400}"
fi

check_section_end "V4 LOGIN FAILURE JOURNAL" "${TAG_VALIDATE}" "e2e"

# ---------------------------------------------------------------------------------------------------
# V4 PARAMETER SECRETS — every marked credential is redacted, and no raw value reaches the dump
# ---------------------------------------------------------------------------------------------------

check_section_start "V4 PARAMETER SECRETS" "${TAG_VALIDATE}" "e2e"

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . debug:parameters --format json 2>/dev/null"
# whitespace is stripped so each json object greps as one line whatever the printer's indentation
V4_SECRETS_JSON_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | tr -d ' \n\t')"

# the fourth major carries more credentials than the third: the signing secrets, the previous jwt one included, the encrypt keys, the metrics
# token and the outbound api key are each marked, so each is named here and read back redacted
V4_UNREDACTED_LIST_STRING=""
for V4_SECRET_KEY_STRING in APP_JWT_SECRET APP_JWT_PREVIOUS_SECRET APP_INTERNAL_AUTH_SECRET APP_ENCRYPT_KEYS APP_METRICS_TOKEN RATES_API_KEY MYSQL_PASSWORD PGSQL_PASSWORD S3_SECRET_KEY AMQP_DSN; do
    V4_SECRET_ENTRY_STRING="$(printf '%s' "${V4_SECRETS_JSON_STRING}" | grep -o "\"environmentKey\":\"${V4_SECRET_KEY_STRING}\"[^}]*" | head -1 || true)"
    if ! grep -q '"value":"\*\*\*\*\*\*\*\*"' <<<"${V4_SECRET_ENTRY_STRING}" || ! grep -q '"isSecret":true' <<<"${V4_SECRET_ENTRY_STRING}"; then
        V4_UNREDACTED_LIST_STRING="${V4_UNREDACTED_LIST_STRING} ${V4_SECRET_KEY_STRING}"
    fi
done
if [[ "" = "${V4_UNREDACTED_LIST_STRING}" ]]; then
    check_pass "the ten credentials of the v4 example are each marked secret and printed redacted"
else
    check_fail "credentials missing, unmarked or printed in clear:${V4_UNREDACTED_LIST_STRING}"
fi

# a negative over an empty dump proves nothing, so the dump must hold the entries first; the raw values are read
# from the example's own .env, the distinctive ones only, since a short password also spells an ordinary value
V4_LEAKED_LIST_STRING=""
if [[ "" != "${V4_SECRETS_JSON_STRING}" ]] && grep -q '"environmentKey":"APP_JWT_SECRET"' <<<"${V4_SECRETS_JSON_STRING}"; then
    for V4_SECRET_KEY_STRING in APP_JWT_SECRET APP_JWT_PREVIOUS_SECRET APP_INTERNAL_AUTH_SECRET APP_METRICS_TOKEN RATES_API_KEY; do
        V4_RAW_VALUE_STRING="$(grep "^${V4_SECRET_KEY_STRING}=" "${REPOSITORY_ROOT_DIRECTORY_STRING}/v4/.example/.env" | head -1 | cut -d= -f2- | tr -d ' \n\t')"
        if [[ "" != "${V4_RAW_VALUE_STRING}" ]] && grep -qF "${V4_RAW_VALUE_STRING}" <<<"${V4_SECRETS_JSON_STRING}"; then
            V4_LEAKED_LIST_STRING="${V4_LEAKED_LIST_STRING} ${V4_SECRET_KEY_STRING}"
        fi
    done
    if [[ "" = "${V4_LEAKED_LIST_STRING}" ]] && ! grep -q 'guest:guest' <<<"${V4_SECRETS_JSON_STRING}"; then
        check_pass "no raw credential of the example's .env appears anywhere in the dump"
    else
        check_fail "the dump carries a raw credential:${V4_LEAKED_LIST_STRING:- the amqp dsn}"
    fi
else
    check_fail "debug:parameters printed no dump to inspect for a raw credential (${RUN_IN_DEV_OUTPUT_STRING:0:300})"
fi

if grep -q 'tcp(' <<<"${V4_SECRETS_JSON_STRING}"; then
    check_fail "a parameter assembles a readable connection string: $(printf '%s' "${V4_SECRETS_JSON_STRING}" | grep -o '"name":"[^"]*"[^}]*tcp([^}]*' | head -1)"
else
    check_pass "no parameter assembles a readable connection string out of the integration keys"
fi

V4_TITLE_ENTRY_STRING="$(printf '%s' "${V4_SECRETS_JSON_STRING}" | grep -o '"name":"app.catalog_title"[^}]*' | head -1 || true)"
if grep -q 'MelodyExampleCatalog' <<<"${V4_TITLE_ENTRY_STRING}" && grep -q '"isSecret":false' <<<"${V4_TITLE_ENTRY_STRING}"; then
    check_pass "an ordinary parameter still prints in clear"
else
    check_fail "the ordinary parameter is not printed in clear: ${V4_TITLE_ENTRY_STRING:-<entry missing>}"
fi

check_section_end "V4 PARAMETER SECRETS" "${TAG_VALIDATE}" "e2e"

# ---------------------------------------------------------------------------------------------------
# V4 ROLE GRANT — example:grant:role writes the role through the repository's atomic door, on mysql
# ---------------------------------------------------------------------------------------------------

check_section_start "V4 ROLE GRANT" "${TAG_VALIDATE}" "e2e"

# the grant is read out of band, on the row the door wrote; the reset after it gives the role back. A session
# opened BEFORE the grant carries the authority the account holds now, and a password changed behind the
# application closes it: the cookie is carried across the container shells in this shell
V4_SIGN_IN_SNIPPET_STRING="wget -q -S -O /dev/null --header='Content-Type: application/json' --header='Accept: application/json'"
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "${V4_SIGN_IN_SNIPPET_STRING} --post-data='{\"username\":\"user\",\"password\":\"user\"}' \"\${EXAMPLE_V4_BASE_URL}/login/check/\" 2>&1 | sed -n 's/^ *Set-Cookie: *\([^;]*\).*/session_cookie=\1/p' | head -1"
V4_AUTHORITY_COOKIE_STRING="$(sed -n 's/^session_cookie=//p' <<<"${RUN_IN_DEV_OUTPUT_STRING}" | head -1 || true)"
V4_AUTHORITY_STATUS_SNIPPET_STRING="wget -q -S -O /dev/null --header='Cookie: ${V4_AUTHORITY_COOKIE_STRING}' --header='Accept: application/json' \"\${EXAMPLE_V4_BASE_URL}/outbox/status\" 2>&1 | sed -n 's/^ *HTTP\/[0-9.]* \([0-9]*\).*/status=\1/p' | tail -1"
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "${V4_AUTHORITY_STATUS_SNIPPET_STRING}"
V4_STATUS_BEFORE_GRANT_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | sed -n 's/^status=//p' | tail -1)"

# the directory is seeded flat, one role per account, and the role hierarchy widens it
V4_ADMIN_ROLES_STRING="$(e2e_mysql_scalar "melody_example_v4" "SELECT roles FROM melody_example_v4_user WHERE username = 'admin'")"
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "COOKIE=\$(${V4_SIGN_IN_SNIPPET_STRING} --post-data='{\"username\":\"admin\",\"password\":\"admin\"}' \"\${EXAMPLE_V4_BASE_URL}/login/check/\" 2>&1 | sed -n 's/^ *Set-Cookie: *\([^;]*\).*/\1/p' | head -1)
    for ROUTE in /categories/api/read/ /products/api/read/; do
        wget -q -S -O /dev/null --header \"Cookie: \${COOKIE}\" --header='Accept: application/json' \"\${EXAMPLE_V4_BASE_URL}\${ROUTE}\" 2>&1 | sed -n 's/^ *HTTP\/[0-9.]* \([0-9]*\).*/status=\1/p' | tail -1
    done"
V4_ADMIN_STATUSES_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | sed -n 's/^status=//p' | tr '\n' ',')"
if [[ "ROLE_ADMIN" = "${V4_ADMIN_ROLES_STRING}" && "200,200" = "${V4_ADMIN_STATUSES_STRING%,}" ]]; then
    check_pass "the admin is stored with ROLE_ADMIN alone and reads the catalogue and the products through the role hierarchy"
else
    check_fail "the flat seed or the hierarchy did not hold: admin roles ${V4_ADMIN_ROLES_STRING:-<no answer>}, catalogue and products answered ${V4_ADMIN_STATUSES_STRING:-<none>}"
fi

V4_GRANT_AUDIT_BEFORE_STRING="$(e2e_mysql_scalar "melody_example_v4" "SELECT COALESCE(MAX(id), 0) FROM melody_example_v4_audit")"
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . example:grant:role --role ROLE_EDITOR user 2>&1 | sed 's/\x1b\[[0-9;]*m//g'"
V4_GRANTED_ROLES_STRING="$(e2e_mysql_scalar "melody_example_v4" "SELECT roles FROM melody_example_v4_user WHERE username = 'user'")"
if grep -q 'granted role "ROLE_EDITOR" to user "user"' <<<"${RUN_IN_DEV_OUTPUT_STRING}" \
    && ! grep -q 'were not told' <<<"${RUN_IN_DEV_OUTPUT_STRING}" \
    && [[ "ROLE_USER,ROLE_EDITOR" = "${V4_GRANTED_ROLES_STRING}" ]]; then
    check_pass "v4 example:grant:role wrote the widened role set through the atomic door and told the cache listeners (row read out of band)"
else
    check_fail "the v4 grant did not land on the row: output ${RUN_IN_DEV_OUTPUT_STRING:-<empty>}, roles ${V4_GRANTED_ROLES_STRING:-<no answer>}"
fi

# the audit trail names the console run that granted the role, by the process id its own journal records carry
V4_GRANT_ACTOR_STRING="$(e2e_mysql_scalar "melody_example_v4" "SELECT actor FROM melody_example_v4_audit WHERE id > ${V4_GRANT_AUDIT_BEFORE_STRING:-0} AND entity = 'user' ORDER BY id DESC LIMIT 1")"
V4_GRANT_PROCESS_ID_STRING="${V4_GRANT_ACTOR_STRING#process:}"
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "grep -c '\"message\":\"starting cli application\".*\"processId\":\"${V4_GRANT_PROCESS_ID_STRING:-none}\"' var/log/dev.log"
if [[ "${V4_GRANT_ACTOR_STRING}" =~ ^process:[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$ ]] && [[ "1" = "${RUN_IN_DEV_OUTPUT_STRING}" ]]; then
    check_pass "the grant's audit row names the console run as its actor (${V4_GRANT_ACTOR_STRING}), the process id of the run's own journal record"
else
    check_fail "the grant's audit actor is ${V4_GRANT_ACTOR_STRING:-<no row>}, with ${RUN_IN_DEV_OUTPUT_STRING:-<no answer>} journal records starting that process: wanted process:<the run's id> and exactly one"
fi

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . example:grant:role -r ROLE_EDITOR user 2>&1 | sed 's/\x1b\[[0-9;]*m//g'"
V4_REGRANTED_ROLES_STRING="$(e2e_mysql_scalar "melody_example_v4" "SELECT roles FROM melody_example_v4_user WHERE username = 'user'")"
if grep -q 'already holds role "ROLE_EDITOR"' <<<"${RUN_IN_DEV_OUTPUT_STRING}" \
    && [[ "ROLE_USER,ROLE_EDITOR" = "${V4_REGRANTED_ROLES_STRING}" ]]; then
    check_pass "a second grant of the same role is answered as held and appends nothing"
else
    check_fail "the second grant did not read the row as held: output ${RUN_IN_DEV_OUTPUT_STRING:-<empty>}, roles ${V4_REGRANTED_ROLES_STRING:-<no answer>}"
fi

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . example:grant:role user >/tmp/grant-v4-bare.log 2>&1; echo \"bare_exit=\$?\"; if grep -q 'Required flag \"role\" not set' /tmp/grant-v4-bare.log; then echo bare_named=1; else echo bare_named=0; fi; rm -f /tmp/grant-v4-bare.log"
V4_BARE_GRANT_ROLES_STRING="$(e2e_mysql_scalar "melody_example_v4" "SELECT roles FROM melody_example_v4_user WHERE username = 'user'")"
if grep -qx 'bare_exit=1' <<<"${RUN_IN_DEV_OUTPUT_STRING}" && grep -qx 'bare_named=1' <<<"${RUN_IN_DEV_OUTPUT_STRING}" \
    && [[ "ROLE_USER,ROLE_EDITOR" = "${V4_BARE_GRANT_ROLES_STRING}" ]]; then
    check_pass "example:grant:role without --role is refused before it runs, naming the required flag, and the row is untouched"
else
    check_fail "the grant without --role was not refused by the framework: ${RUN_IN_DEV_OUTPUT_STRING:-<empty>}, roles ${V4_BARE_GRANT_ROLES_STRING:-<no answer>}"
fi

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "${V4_AUTHORITY_STATUS_SNIPPET_STRING}"
V4_STATUS_AFTER_GRANT_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | sed -n 's/^status=//p' | tail -1)"
if [[ -n "${V4_AUTHORITY_COOKIE_STRING}" && "403" = "${V4_STATUS_BEFORE_GRANT_STRING}" && "200" = "${V4_STATUS_AFTER_GRANT_STRING}" ]]; then
    check_pass "a session opened before the grant carries the granted role on its next request (403 before, 200 after)"
else
    check_fail "the session did not follow the account's roles: cookie ${V4_AUTHORITY_COOKIE_STRING:-<none>}, before ${V4_STATUS_BEFORE_GRANT_STRING:-<none>}, after ${V4_STATUS_AFTER_GRANT_STRING:-<none>}"
fi

e2e_mysql_scalar "melody_example_v4" "UPDATE melody_example_v4_user SET password = CONCAT(password, 'x') WHERE username = 'user'" >/dev/null
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "${V4_AUTHORITY_STATUS_SNIPPET_STRING}"
V4_STATUS_AFTER_PASSWORD_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | sed -n 's/^status=//p' | tail -1)"
if [[ "401" = "${V4_STATUS_AFTER_PASSWORD_STRING}" ]]; then
    check_pass "a password changed behind the application closes the session opened under the old one (answered ${V4_STATUS_AFTER_PASSWORD_STRING})"
else
    check_fail "the session outlived the password change: answered ${V4_STATUS_AFTER_PASSWORD_STRING:-<none>}"
fi

check_section_end "V4 ROLE GRANT" "${TAG_VALIDATE}" "e2e"

# ---------------------------------------------------------------------------------------------------
# V4 DATABASE RESET — example:db:reset restores the one state this application has
# ---------------------------------------------------------------------------------------------------

check_section_start "V4 DATABASE RESET" "${TAG_VALIDATE}" "e2e"

# THIS SECTION DESTROYS LIVE DATA, which is the command's purpose: it gives back what the grant above widened and
# leaves the database as a fresh volume holds it. What the checks read is the database itself
V4_EXAMPLE_TABLE_COUNT_STATEMENT_STRING="SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = 'melody_example_v4' AND table_name IN ('melody_example_v4_category', 'melody_example_v4_currency', 'melody_example_v4_product', 'melody_example_v4_user', 'melody_example_v4_identifier_sequence', 'melody_example_v4_catalog_journal', 'melody_example_v4_two_factor', 'melody_example_v4_two_factor_pending', 'melody_example_v4_welcome_email_delivery')"

# a bearer jwt minted before the reset carries the incarnation of the generation hash the reset clears: the hash
# a later read creates comes back under another one, so the token is refused though its counters match again
V4_JWT_STATUS_SNIPPET_STRING="wget -q -S -O /dev/null --header=\"Authorization: Bearer \${TOKEN}\" \"\${EXAMPLE_V4_BASE_URL}/secure/me/\" 2>&1 | sed -n 's/^ *HTTP\/[0-9.]* \([0-9]*\).*/\1/p' | head -1"
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . auth:token --user user-1 --role ROLE_USER 2>/dev/null | grep -oE '[A-Za-z0-9_-]+[.][A-Za-z0-9_-]+[.][A-Za-z0-9_-]+' | tail -1"
V4_PRE_RESET_JWT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "TOKEN='${V4_PRE_RESET_JWT_STRING}'; ${V4_JWT_STATUS_SNIPPET_STRING}"
V4_PRE_RESET_JWT_STATUS_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . example:db:reset 2>&1 | sed 's/\x1b\[[0-9;]*m//g'"
V4_RESET_REFUSAL_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
V4_TABLE_COUNT_AFTER_REFUSAL_STRING="$(e2e_mysql_scalar "melody_example_v4" "${V4_EXAMPLE_TABLE_COUNT_STATEMENT_STRING}")"
if grep -q 'nothing was touched' <<<"${V4_RESET_REFUSAL_STRING}" \
    && grep -q 'melody_example_v4_two_factor' <<<"${V4_RESET_REFUSAL_STRING}" \
    && [[ "9" = "${V4_TABLE_COUNT_AFTER_REFUSAL_STRING}" ]]; then
    check_pass "v4 example:db:reset without --force names what it would drop and drops nothing (9 tables still standing)"
else
    check_fail "the v4 reset refusal did not hold (${V4_RESET_REFUSAL_STRING:-<empty>}, tables ${V4_TABLE_COUNT_AFTER_REFUSAL_STRING:-<no answer>})"
fi

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . example:db:reset --force 2>&1 | sed 's/\x1b\[[0-9;]*m//g'"
if grep -q 'catalogue reset: the schema was dropped and recreated on mysql:3306/melody_example_v4' <<<"${RUN_IN_DEV_OUTPUT_STRING}" \
    && grep -q 'the nomenclature was reseeded' <<<"${RUN_IN_DEV_OUTPUT_STRING}" \
    && grep -q 'cache cleared: ' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v4 example:db:reset --force reports each step it performed, where, and the cache it cleared"
else
    check_fail "v4 example:db:reset --force did not report its steps (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

V4_BOOKKEEPING_COUNT_STRING="$(e2e_mysql_scalar "melody_example_v4" "SELECT COUNT(*) FROM bun_migrations")"
V4_TABLE_COUNT_AFTER_RESET_STRING="$(e2e_mysql_scalar "melody_example_v4" "${V4_EXAMPLE_TABLE_COUNT_STATEMENT_STRING}")"
if [[ "1" = "${V4_BOOKKEEPING_COUNT_STRING}" ]] && [[ "9" = "${V4_TABLE_COUNT_AFTER_RESET_STRING}" ]]; then
    check_pass "the v4 reset left one bookkeeping row and all nine tables (read out of band)"
else
    check_fail "the v4 reset left ${V4_BOOKKEEPING_COUNT_STRING:-<no answer>} bookkeeping row(s) and ${V4_TABLE_COUNT_AFTER_RESET_STRING:-<no answer>} table(s)"
fi

# the trail's rows are emptied and the reseed is written into it as ONE audit transaction whose actor is the run
V4_AUDIT_ROW_COUNT_STRING="$(e2e_mysql_scalar "melody_example_v4" "SELECT COUNT(*) FROM melody_example_v4_audit")"
V4_AUDIT_GROUPED_COUNT_STRING="$(e2e_mysql_scalar "melody_example_v4" "SELECT COUNT(*) FROM melody_example_v4_audit a JOIN melody_audit_transaction t ON t.id = a.transaction_id WHERE a.operation = 'INSERT' AND t.extras LIKE '%example:db:reset%'")"
V4_AUDIT_TRANSACTION_STRING="$(e2e_mysql_scalar "melody_example_v4" "SELECT CONCAT(COUNT(*), '|', MIN(actor)) FROM melody_audit_transaction")"
if [[ "0" != "${V4_AUDIT_ROW_COUNT_STRING:-0}" ]] && [[ "${V4_AUDIT_ROW_COUNT_STRING}" = "${V4_AUDIT_GROUPED_COUNT_STRING}" ]] \
    && [[ "${V4_AUDIT_TRANSACTION_STRING}" =~ ^1\|process:[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$ ]]; then
    check_pass "the v4 reset emptied the trail and wrote the reseed into it as one transaction: ${V4_AUDIT_ROW_COUNT_STRING} insert entries under the run's ${V4_AUDIT_TRANSACTION_STRING#1|} (read out of band)"
else
    check_fail "the v4 trail after the reset holds ${V4_AUDIT_ROW_COUNT_STRING:-<no answer>} row(s), ${V4_AUDIT_GROUPED_COUNT_STRING:-<no answer>} grouped under the reset, transaction rows ${V4_AUDIT_TRANSACTION_STRING:-<no answer>}"
fi

V4_SEEDED_COUNT_STRING="$(e2e_mysql_scalar "melody_example_v4" "SELECT CONCAT_WS('/', (SELECT COUNT(*) FROM melody_example_v4_category), (SELECT COUNT(*) FROM melody_example_v4_currency), (SELECT COUNT(*) FROM melody_example_v4_product), (SELECT COUNT(*) FROM melody_example_v4_user))")"
V4_RESTORED_ROLES_STRING="$(e2e_mysql_scalar "melody_example_v4" "SELECT roles FROM melody_example_v4_user WHERE username = 'user'")"
if [[ "${V4_SEEDED_COUNT_STRING}" =~ ^[1-9][0-9]*/[1-9][0-9]*/[1-9][0-9]*/[1-9][0-9]*$ ]] && [[ "ROLE_USER" = "${V4_RESTORED_ROLES_STRING}" ]]; then
    check_pass "the v4 reset reseeded all four nomenclatures (categories/currencies/products/accounts = ${V4_SEEDED_COUNT_STRING}) and gave the granted role back"
else
    check_fail "the v4 reset left categories/currencies/products/accounts = ${V4_SEEDED_COUNT_STRING:-<no answer>}, the granted account holding ${V4_RESTORED_ROLES_STRING:-<no answer>}"
fi

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "TOKEN='${V4_PRE_RESET_JWT_STRING}'; ${V4_JWT_STATUS_SNIPPET_STRING}"
V4_POST_RESET_JWT_STATUS_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
if [[ "200" = "${V4_PRE_RESET_JWT_STATUS_STRING}" ]] && [[ "401" = "${V4_POST_RESET_JWT_STATUS_STRING}" ]]; then
    check_pass "a bearer jwt minted before the v4 reset is refused after it (200 before, 401 after): the cleared generation hash comes back under another incarnation"
else
    check_fail "the bearer jwt minted before the v4 reset answered ${V4_PRE_RESET_JWT_STATUS_STRING:-<no answer>} before and ${V4_POST_RESET_JWT_STATUS_STRING:-<no answer>} after, wanted 200 then 401"
fi

check_section_end "V4 DATABASE RESET" "${TAG_VALIDATE}" "e2e"

# ---------------------------------------------------------------------------------------------------
# V4 TWO-FACTOR RELEASE — the enrollment tables the reset recreated cascade their rows with the account
# ---------------------------------------------------------------------------------------------------

check_section_start "V4 TWO-FACTOR RELEASE" "${TAG_VALIDATE}" "e2e"

# the half that holds when no listener runs: the active and the pending enrollment each declare a foreign key that
# cascades the row with the account, read out of information_schema on the schema the reset just applied
V4_TWO_FACTOR_CASCADE_STRING="$(e2e_mysql_scalar "melody_example_v4" "SELECT CONCAT((SELECT COUNT(*) FROM information_schema.REFERENTIAL_CONSTRAINTS WHERE CONSTRAINT_SCHEMA = 'melody_example_v4' AND TABLE_NAME = 'melody_example_v4_two_factor' AND REFERENCED_TABLE_NAME = 'melody_example_v4_user' AND DELETE_RULE = 'CASCADE'), '/', (SELECT COUNT(*) FROM information_schema.REFERENTIAL_CONSTRAINTS WHERE CONSTRAINT_SCHEMA = 'melody_example_v4' AND TABLE_NAME = 'melody_example_v4_two_factor_pending' AND REFERENCED_TABLE_NAME = 'melody_example_v4_user' AND DELETE_RULE = 'CASCADE'))")"
if [[ "1/1" = "${V4_TWO_FACTOR_CASCADE_STRING}" ]]; then
    check_pass "the v4 active and pending two-factor tables each cascade their rows with the account (foreign keys read out of information_schema after the reset)"
else
    check_fail "the v4 two-factor tables declare active/pending = ${V4_TWO_FACTOR_CASCADE_STRING:-<no answer>} cascading keys onto the user table, wanted 1/1"
fi

check_section_end "V4 TWO-FACTOR RELEASE" "${TAG_VALIDATE}" "e2e"

# ---------------------------------------------------------------------------------------------------
# V4 DEBUG COMMANDS — the dev-registered family answers from the v4 example, and the two commands that
# used to build in order to list now describe by default. The split is asserted on STATE — the state
# column, the scoped block, and the two exit codes — not on the command's own word about itself.
# ---------------------------------------------------------------------------------------------------

check_section_start "V4 DEBUG COMMANDS" "${TAG_VALIDATE}" "e2e"

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . debug:version 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
if grep -q 'MELODY: v' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v4 debug:version reports the framework version"
else
    check_fail "v4 debug:version did not report the framework version (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

# the application declares its own version, set by the build through -ldflags: a build that sets one reports it in the
# meta of every document and in debug:version's application row, a build that sets none reports dev, and the melody row
# stays the framework's
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run -ldflags '-X main.applicationVersion=e2e-2026.09.29' . debug:version --format=json 2>/dev/null | tr -d ' \n\t' | grep -o '\"version\":{\"application\":\"[^\"]*\",\"melody\":\"[^\"]*\"' | head -1 | sed 's/^/stamped=/'
    go run . debug:version --format=json 2>/dev/null | tr -d ' \n\t' | grep -o '\"version\":{\"application\":\"[^\"]*\"' | head -1 | sed 's/^/unstamped=/'"
V4_APPLICATION_VERSION_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
if grep -qx 'stamped="version":{"application":"e2e-2026.09.29","melody":"v4[^"]*"' <<<"${V4_APPLICATION_VERSION_STRING}" \
    && grep -qx 'unstamped="version":{"application":"dev"' <<<"${V4_APPLICATION_VERSION_STRING}"; then
    check_pass "the example reports the version its build stamped through -ldflags, and dev when none was stamped, beside melody's"
else
    check_fail "the example's own version did not follow its build (${V4_APPLICATION_VERSION_STRING:-<empty>})"
fi

# the serving process is the build the dev compose stamps (MELODY_DEV_RUN_COMMAND, -X main.applicationVersion=dev-stack),
# and its /health reports the version that build carries, so the stamp is read off the live process, not off a command run
# beside it; a supervised app on an older command line, or one that ignored the stamp, answers dev
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "wget -q -O - \"\${EXAMPLE_V4_BASE_URL}/health\" 2>/dev/null | tr -d ' \n\t' | grep -o '\"version\":\"[^\"]*\"' | head -1 | sed 's/^/serving=/'"
V4_SERVING_VERSION_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
if grep -qx 'serving="version":"dev-stack"' <<<"${V4_SERVING_VERSION_STRING}"; then
    check_pass "the supervised example's /health reports the version its serving build was stamped with"
else
    check_fail "the supervised example's /health did not report the stamped serving version dev-stack (${V4_SERVING_VERSION_STRING:-<empty>}) — a dev-v4 container created before the stamp needs ./dc up -d dev-v4"
fi

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . debug:events --format=json 2>/dev/null"
V4_EVENTS_JSON_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | tr -d ' \n\t')"
if grep -q '"command":"debug:events"' <<<"${V4_EVENTS_JSON_STRING}"; then
    check_pass "v4 debug:events answers its json envelope"
else
    check_fail "v4 debug:events did not answer its envelope (${V4_EVENTS_JSON_STRING:-<empty>})"
fi

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . debug:middleware 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
V4_MIDDLEWARE_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
if grep -q 'static' <<<"${V4_MIDDLEWARE_OUTPUT_STRING}"; then
    check_pass "v4 debug:middleware lists the static middleware of the example's pipeline"
else
    check_fail "v4 debug:middleware did not list the pipeline (${V4_MIDDLEWARE_OUTPUT_STRING:-<empty>})"
fi

# the describing listing carries what only the description channel knows: the definition name, the
# priority the ordering used and the status of each entry. The build channel hands back the built chain
# alone, so a listing produced by building could name none of the three
if grep -q 'priority' <<<"${V4_MIDDLEWARE_OUTPUT_STRING}" && grep -q 'reason' <<<"${V4_MIDDLEWARE_OUTPUT_STRING}"; then
    check_pass "v4 debug:middleware describes the pipeline rather than building it"
else
    check_fail "v4 debug:middleware did not carry the description columns (${V4_MIDDLEWARE_OUTPUT_STRING:-<empty>})"
fi

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . debug:container 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
V4_CONTAINER_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
if grep -q 'service.example.product.repository' <<<"${V4_CONTAINER_OUTPUT_STRING}"; then
    check_pass "v4 debug:container lists the example's registered services"
else
    check_fail "v4 debug:container did not list the example services (${V4_CONTAINER_OUTPUT_STRING:-<empty>})"
fi

# the scoped block is the half the pre-repair listing could not reach at all: it walked Names(), which
# does not see scoped registrations, so a scoped definition was invisible to the command that exists to
# show what the container holds
if grep -q 'service-example-reporting-request-trail' <<<"${V4_CONTAINER_OUTPUT_STRING}"; then
    check_pass "v4 debug:container lists the request-scoped report trail"
else
    check_fail "v4 debug:container does not list the scoped report trail (${V4_CONTAINER_OUTPUT_STRING:-<empty>})"
fi

# state, not the command's word: a service the boot never resolved reads registered, which it can only
# do if nothing ran its provider. The old listing called Get on every name, so every row would read built
if grep -q 'service.example.product.repository *| registered' <<<"${V4_CONTAINER_OUTPUT_STRING}"; then
    check_pass "v4 debug:container ran no provider for the listing"
else
    check_fail "v4 debug:container built a service it only had to list (${V4_CONTAINER_OUTPUT_STRING:-<empty>})"
fi

# the deployment gate, end to end: the bare listing succeeds where the sweep refuses. The scoped report
# trail depends on the request context, which a console process has no scope carrying — so --build has a
# real failure to report here, and that is what makes the two exit codes a measurement rather than a pair
# of zeroes
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . debug:container >/dev/null 2>&1; echo status=\$?"
if grep -q 'status=0' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v4 debug:container exits zero when it only describes"
else
    check_fail "v4 debug:container did not exit zero while describing (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . debug:container --build --format=json 2>/dev/null"
V4_CONTAINER_BUILD_JSON_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | tr -d ' \n\t')"
# the fourth major's sweep reaches every service a console process holds: the phase values are recognised and a
# request-scoped service is reported in its scope rather than built outside one, so the example's sweep has no
# failure to report — a regression that left one unresolvable is what turns this red
if grep -q '"error":""' <<<"${V4_CONTAINER_BUILD_JSON_STRING}" \
    && ! grep -q '"error":"[^"]' <<<"${V4_CONTAINER_BUILD_JSON_STRING}" \
    && ! grep -q '"code":"debug.buildFailed"' <<<"${V4_CONTAINER_BUILD_JSON_STRING}"; then
    check_pass "v4 debug:container --build builds every listed service and reports no failure"
else
    check_fail "v4 debug:container --build left a service unbuilt or reported a failure (${V4_CONTAINER_BUILD_JSON_STRING:0:600})"
fi

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . debug:container --build >/dev/null 2>&1; echo status=\$?"
if grep -q 'status=0' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v4 debug:container --build passes as a deployment gate on the example, whose every service resolves"
else
    check_fail "v4 debug:container --build failed the gate on the example (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

# the two discriminators the dispatch breaks ties on: without them two overlapping routes render
# identically and the command cannot answer which one responds
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . debug:router --limit=3 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
if grep -q 'priority' <<<"${RUN_IN_DEV_OUTPUT_STRING}" && grep -q 'order' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v4 debug:router reports the priority and the registration order"
else
    check_fail "v4 debug:router did not report the discriminators (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

# the example arms the parallel teardown in main.go, so the plan the listing prints is the one a stopping process
# walks: the block names its waves, and the one edge the example declares — the notification hub, which logs its
# own close, closes before the logger — is read on both ends of the edge, with the ordering the plan proved for it
if grep -q 'TEARDOWN (DEPENDENCY WAVES)' <<<"${V4_CONTAINER_OUTPUT_STRING}"; then
    check_pass "v4 debug:container prints the armed teardown plan in dependency waves"
else
    check_fail "v4 debug:container printed no teardown plan in waves (${V4_CONTAINER_OUTPUT_STRING:-<empty>})"
fi

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . debug:container --format=json 2>/dev/null"
V4_CONTAINER_JSON_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | tr -d ' \n\t')"
V4_HUB_TEARDOWN_STRING="$(printf '%s' "${V4_CONTAINER_JSON_STRING}" | grep -o '"name":"service.example.catalog_notification_hub"[^}]*}[^}]*}' | head -1 || true)"
V4_LOGGER_TEARDOWN_STRING="$(printf '%s' "${V4_CONTAINER_JSON_STRING}" | grep -o '"name":"service.logger"[^}]*}[^}]*}' | head -1 || true)"
V4_HUB_WAVE_STRING="$(grep -o '"wave":[0-9]*' <<<"${V4_HUB_TEARDOWN_STRING}" | head -1 | cut -d: -f2 || true)"
V4_LOGGER_WAVE_STRING="$(grep -o '"wave":[0-9]*' <<<"${V4_LOGGER_TEARDOWN_STRING}" | head -1 | cut -d: -f2 || true)"
# the fourth major's logger closes after the redis connection too, so it sits in a later wave than the third's; what
# holds is the edge: the hub names the logger among what it closes before, the logger names the hub among what it
# closes after, and the logger's wave comes later
if grep -q '"closedBefore":\[[^]]*"service:service.logger"' <<<"${V4_HUB_TEARDOWN_STRING}" \
    && grep -q '"ordering":"proved"' <<<"${V4_HUB_TEARDOWN_STRING}" \
    && grep -q '"closedAfter":\[[^]]*"service:service.example.catalog_notification_hub"' <<<"${V4_LOGGER_TEARDOWN_STRING}" \
    && [[ -n "${V4_HUB_WAVE_STRING}" && -n "${V4_LOGGER_WAVE_STRING}" ]] && [[ ${V4_HUB_WAVE_STRING} -lt ${V4_LOGGER_WAVE_STRING} ]]; then
    check_pass "v4 teardown plan: the notification hub closes in wave ${V4_HUB_WAVE_STRING} before the logger in wave ${V4_LOGGER_WAVE_STRING}, the edge proved on both ends"
else
    check_fail "v4 teardown plan does not order the hub before the logger (hub ${V4_HUB_TEARDOWN_STRING:-<missing>}; logger ${V4_LOGGER_TEARDOWN_STRING:-<missing>})"
fi

# the order the example registers its middlewares in is the order they wrap the handler: the metrics outermost,
# then the compression of the answer, then the timing that reports the duration, then the journal flush the timing
# measures. The json listing names each
# by its constructor, so the positions are read off the one document
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . debug:middleware --format=json 2>/dev/null"
V4_MIDDLEWARE_ORDER_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | tr -d ' \n\t' | grep -o 'NewMetricsMiddleware\|CompressionMiddleware\|NewTimingMiddleware\|NewCatalogJournalFlushMiddleware\|NewTracingMiddleware' | tr '\n' ',' || true)"
if [[ "NewMetricsMiddleware,CompressionMiddleware,NewTimingMiddleware,NewCatalogJournalFlushMiddleware,NewTracingMiddleware," == "${V4_MIDDLEWARE_ORDER_STRING}" ]]; then
    check_pass "v4 debug:middleware lists metrics, compression, timing, the journal flush and tracing in the order the example registers them"
else
    check_fail "v4 debug:middleware lists the example's middlewares out of order: ${V4_MIDDLEWARE_ORDER_STRING:-<none>}"
fi

# the manifest is filtered by zone: the health route is exposed in the public zone only, so the frontend export must
# leave it out while the public one carries it — the second arm is what makes the absence a filter rather than a gap
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . melody:routes:manifest --zone frontend 2>/dev/null | grep -c '\"pattern\": \"/health\"'; go run . melody:routes:manifest --zone public 2>/dev/null | grep -c '\"pattern\": \"/health\"'"
V4_MANIFEST_COUNTS_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | tr '\n' ',')"
if [[ "0,1" == "${V4_MANIFEST_COUNTS_STRING%,}" ]]; then
    check_pass "melody:routes:manifest --zone frontend leaves out /health, which --zone public carries"
else
    check_fail "the manifest zones did not filter /health (frontend,public counts: ${V4_MANIFEST_COUNTS_STRING:-<none>})"
fi

# the standard flags every listing command shares, read on debug:router because its route table is fixed by the
# code: the order, the window and the two refusals the flag validators own, the pretty form of the one document, and
# the verbose table. Each arm is read against the plain ascending listing of the same process, so a flag that did
# nothing would answer the control's value
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "PATTERNS=\$(go run . debug:router --format=json 2>/dev/null | tr -d ' \n\t' | grep -o '\"pattern\":\"[^\"]*\"')
    printf '%s\n' \"\${PATTERNS}\" | sed -n '1p' | sed 's/^/asc_first=/'
    printf '%s\n' \"\${PATTERNS}\" | sed -n '2p' | sed 's/^/asc_second=/'
    printf '%s\n' \"\${PATTERNS}\" | sed -n '\$p' | sed 's/^/asc_last=/'
    go run . debug:router --format=json --order=desc 2>/dev/null | tr -d ' \n\t' | grep -o '\"pattern\":\"[^\"]*\"' | head -1 | sed 's/^/desc_first=/'
    go run . debug:router --format=json --offset=1 --limit=1 2>/dev/null | tr -d ' \n\t' | grep -o '\"pattern\":\"[^\"]*\"' | tr '\n' ',' | sed 's/^/window=/'
    echo
    go run . debug:router --limit=-1 >/tmp/router-flags.log 2>&1
    echo \"negative_limit_exit=\$?\"
    if grep -q 'limit may not be negative' /tmp/router-flags.log; then echo negative_limit_named=1; else echo negative_limit_named=0; fi
    go run . debug:router --format=bogus >/tmp/router-flags.log 2>&1
    echo \"bogus_format_exit=\$?\"
    if grep -q 'unsupported output format \"bogus\"' /tmp/router-flags.log; then echo bogus_format_named=1; else echo bogus_format_named=0; fi
    go run . debug:router --format=json-pretty 2>/dev/null >/tmp/router-pretty.json
    echo \"pretty_lines=\$(wc -l </tmp/router-pretty.json)\"
    go run . debug:router --format=json 2>/dev/null | tr -d ' \n\t' | grep -o '\"data\":.*' | md5sum | cut -c1-32 | sed 's/^/json_data=/'
    tr -d ' \n\t' </tmp/router-pretty.json | grep -o '\"data\":.*' | md5sum | cut -c1-32 | sed 's/^/pretty_data=/'
    echo \"verbose_columns=\$(go run . debug:router --limit=1 --verbose --table-width=400 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g' | grep -c '| requirements | defaults | attributes')\"
    echo \"plain_columns=\$(go run . debug:router --limit=1 --table-width=400 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g' | grep -c '| requirements')\"
    rm -f /tmp/router-flags.log /tmp/router-pretty.json"
V4_ROUTER_FLAGS_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

v4_router_flags_value() {
    printf '%s' "${V4_ROUTER_FLAGS_OUTPUT_STRING}" | grep -o "^${1}=.*" | head -1 | cut -d= -f2- || true
}

if [[ -n "$(v4_router_flags_value asc_last)" ]] && [[ "$(v4_router_flags_value asc_first)" != "$(v4_router_flags_value asc_last)" ]] && [[ "$(v4_router_flags_value asc_last)" == "$(v4_router_flags_value desc_first)" ]]; then
    check_pass "debug:router --order=desc opens on the route the ascending listing closes on ($(v4_router_flags_value desc_first))"
else
    check_fail "debug:router --order=desc did not reverse the listing (asc $(v4_router_flags_value asc_first)..$(v4_router_flags_value asc_last), desc first $(v4_router_flags_value desc_first))"
fi

if [[ -n "$(v4_router_flags_value asc_second)" ]] && [[ "$(v4_router_flags_value asc_second)," == "$(v4_router_flags_value window)" ]]; then
    check_pass "debug:router --offset=1 --limit=1 answers exactly the second route of the listing"
else
    check_fail "debug:router --offset=1 --limit=1 did not answer the second route alone (second $(v4_router_flags_value asc_second), window $(v4_router_flags_value window))"
fi

if [[ "0" != "$(v4_router_flags_value negative_limit_exit)" ]] && [[ "1" == "$(v4_router_flags_value negative_limit_named)" ]] && [[ "0" != "$(v4_router_flags_value bogus_format_exit)" ]] && [[ "1" == "$(v4_router_flags_value bogus_format_named)" ]]; then
    check_pass "debug:router refuses --limit=-1 and --format=bogus with a non-zero exit, each naming the refused value"
else
    check_fail "the flag validators did not refuse (limit $(v4_router_flags_value negative_limit_exit)/$(v4_router_flags_value negative_limit_named), format $(v4_router_flags_value bogus_format_exit)/$(v4_router_flags_value bogus_format_named))"
fi

if [[ 1 -lt "$(v4_router_flags_value pretty_lines)" ]] && [[ -n "$(v4_router_flags_value json_data)" ]] && [[ "$(v4_router_flags_value json_data)" == "$(v4_router_flags_value pretty_data)" ]]; then
    check_pass "--format=json-pretty spreads the same document over $(v4_router_flags_value pretty_lines) lines"
else
    check_fail "--format=json-pretty is not the json document indented ($(v4_router_flags_value pretty_lines) lines, data $(v4_router_flags_value json_data) vs $(v4_router_flags_value pretty_data))"
fi

if [[ "1" == "$(v4_router_flags_value verbose_columns)" ]] && [[ "0" == "$(v4_router_flags_value plain_columns)" ]]; then
    check_pass "debug:router --verbose adds the requirements, defaults and attributes columns the plain table leaves out"
else
    check_fail "debug:router --verbose did not add the detail columns (verbose $(v4_router_flags_value verbose_columns), plain $(v4_router_flags_value plain_columns))"
fi

# the static file server answers ahead of routing and the router takes a door with or without its trailing slash, so
# every door's first segment, and every locale of a localized door, is held against MELODY_STATIC_EXCLUDED_PATHS: a
# file dropped under public/ with a door's name must never be served in place of the door. The route table is the one
# debug:router prints; an entry claims what it prefixes and, with a trailing slash, its bare spelling
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "EXCLUDED=\$(grep '^MELODY_STATIC_EXCLUDED_PATHS=' .env | cut -d= -f2-)
    go run . debug:router --format=json 2>/dev/null | tr -d ' \n\t' | grep -o '\"pattern\":\"[^\"]*\"[^}]*\"locales\":\"[^\"]*\"' \
        | sed 's/^\"pattern\":\"\([^\"]*\)\".*\"locales\":\"\([^\"]*\)\"$/\1 \2/' \
        | awk -v excluded=\"\${EXCLUDED}\" '
            function covered(path,    count, index_, entry, bare) {
                count = split(excluded, entries, \",\")
                for (index_ = 1; index_ <= count; index_++) {
                    entry = entries[index_]
                    if (\"\" == entry) { continue }
                    if (substr(path, 1, length(entry)) == entry) { return 1 }
                    bare = entry
                    sub(/\/+\$/, \"\", bare)
                    if (\"\" != bare && path == bare) { return 1 }
                }
                return 0
            }
            {
                routes++
                paths[1] = \$1
                pathCount = 1
                if (\$1 ~ /^\/:_locale/) {
                    pathCount = split(\$2, locales, \",\")
                    for (localeIndex = 1; localeIndex <= pathCount; localeIndex++) {
                        paths[localeIndex] = \"/\" locales[localeIndex] substr(\$1, length(\"/:_locale\") + 1)
                    }
                }
                for (pathIndex = 1; pathIndex <= pathCount; pathIndex++) {
                    if (0 == covered(paths[pathIndex])) { uncovered = uncovered paths[pathIndex] \",\" }
                }
            }
            END { print \"routes=\" routes; print \"uncovered=\" uncovered }'"
V4_STATIC_EXCLUSION_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
V4_STATIC_EXCLUSION_ROUTES_STRING="$(printf '%s' "${V4_STATIC_EXCLUSION_STRING}" | grep -o '^routes=.*' | cut -d= -f2- || true)"
V4_STATIC_EXCLUSION_UNCOVERED_STRING="$(printf '%s' "${V4_STATIC_EXCLUSION_STRING}" | grep -o '^uncovered=.*' | cut -d= -f2- || true)"
if [[ "${V4_STATIC_EXCLUSION_ROUTES_STRING:-0}" -gt 40 ]] && [[ -z "${V4_STATIC_EXCLUSION_UNCOVERED_STRING}" ]] && grep -qx 'uncovered=' <<<"${V4_STATIC_EXCLUSION_STRING}"; then
    check_pass "every one of the ${V4_STATIC_EXCLUSION_ROUTES_STRING} doors debug:router lists, each locale of the localized catalogue expanded, is claimed by MELODY_STATIC_EXCLUDED_PATHS"
else
    check_fail "MELODY_STATIC_EXCLUDED_PATHS leaves doors a file under public/ could shadow (routes ${V4_STATIC_EXCLUSION_ROUTES_STRING:-<none>}, uncovered ${V4_STATIC_EXCLUSION_UNCOVERED_STRING:-<none>}): ${V4_STATIC_EXCLUSION_STRING:0:400}"
fi

# the listing a console process prints: the example's required kernel.request listener is in the table, and the two
# security listeners, which only the http serving process registers, are named apart rather than left out
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . debug:events --format=json --verbose 2>/dev/null"
V4_EVENTS_VERBOSE_JSON_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | tr -d '\n\t')"
if grep -q '"eventName":"kernel.request","order":[0-9]*,"source":"listener","owner":"-","listenerName":"[^"]*registerRequiredRequestContextListener[^"]*","runsAfterFailure":false,"config":{"priority":[0-9-]*,"name":"","tags":\[\],"failure":{"required":true' <<<"${V4_EVENTS_VERBOSE_JSON_STRING// /}" \
    && grep -q 'security access control listener' <<<"$(grep -o '"servingProcessListeners": *\[.*' <<<"${V4_EVENTS_VERBOSE_JSON_STRING}")"; then
    check_pass "debug:events lists the example's required kernel.request listener and names the access control listener as the serving process's"
else
    check_fail "debug:events did not carry the required listener and the serving process's listeners (${V4_EVENTS_VERBOSE_JSON_STRING:-<empty>})"
fi

# --build asks the chain to be constructed rather than described: every entry the example registers must build
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . debug:middleware --build --format=json 2>/dev/null; echo \"status=\$?\""
V4_MIDDLEWARE_BUILD_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | tr -d ' \n\t')"
V4_MIDDLEWARE_BUILT_INTEGER="$(printf '%s' "${V4_MIDDLEWARE_BUILD_STRING}" | { grep -o '"status":"built"' || true; } | wc -l | tr -d ' ')"
V4_MIDDLEWARE_TOTAL_STRING="$(printf '%s' "${V4_MIDDLEWARE_BUILD_STRING}" | grep -o '"total":[0-9]*' | head -1 | cut -d: -f2 || true)"
if grep -q 'status=0$' <<<"${V4_MIDDLEWARE_BUILD_STRING}" && [[ 0 -lt "${V4_MIDDLEWARE_BUILT_INTEGER}" ]] && [[ "${V4_MIDDLEWARE_TOTAL_STRING}" == "${V4_MIDDLEWARE_BUILT_INTEGER}" ]]; then
    check_pass "debug:middleware --build exits zero with all ${V4_MIDDLEWARE_BUILT_INTEGER} entries of the chain built"
else
    check_fail "debug:middleware --build did not build the whole chain (built ${V4_MIDDLEWARE_BUILT_INTEGER} of ${V4_MIDDLEWARE_TOTAL_STRING:-?}: ${V4_MIDDLEWARE_BUILD_STRING:-<empty>})"
fi

check_section_end "V4 DEBUG COMMANDS" "${TAG_VALIDATE}" "e2e"

# ---------------------------------------------------------------------------------------------------
# V4 STATIC RANGE — the built-in file server of the supervised v4 example answers Range: one range, a multipart set,
# an unsatisfiable set, If-Range, and a range over a precompressed sibling. busybox wget refuses a 206 it did not ask
# for, so the requests go through bash's /dev/tcp as raw_status does, and every slice is compared with the bytes the
# same run downloaded whole, never with the file on disk
# ---------------------------------------------------------------------------------------------------

check_section_start "V4 STATIC RANGE" "${TAG_VALIDATE}" "e2e"

read -r -d '' V4_STATIC_RANGE_SCRIPT <<'SNIPPET' || true
    RANGE_WORK=$(mktemp -d)
    PROBE_PATH="public/assets/e2e-range-probe.txt"
    # a probe a killed run left is removed before this one writes its own
    rm -f "${PROBE_PATH}" "${PROBE_PATH}.gz"
    trap 'rm -rf "${RANGE_WORK}"; rm -f "${PROBE_PATH}" "${PROBE_PATH}.gz"' EXIT
    RANGE_HOST_PORT="${EXAMPLE_V4_BASE_URL#http://}"
    # raw_exchange sends one HTTP/1.0 request for $1 with the extra header lines $2 and splits the reply into
    # $3.head and $3.body
    raw_exchange() {
        exec 3<>"/dev/tcp/${RANGE_HOST_PORT%:*}/${RANGE_HOST_PORT#*:}" || return 1
        printf 'GET %s HTTP/1.0\r\nHost: %s\r\n%bConnection: close\r\n\r\n' "$1" "${RANGE_HOST_PORT}" "$2" >&3
        timeout 10 cat <&3 > "$3.raw" || true
        exec 3<&- 3>&-
        HEAD_BYTES=$(LC_ALL=C awk 'BEGIN { RS = "\r\n\r\n" } NR == 1 { print length($0) + 4; exit }' "$3.raw")
        head -c "${HEAD_BYTES}" "$3.raw" | tr -d '\r' > "$3.head"
        tail -c +"$((HEAD_BYTES + 1))" "$3.raw" > "$3.body"
    }
    status_of() { sed -n '1s/^HTTP\/[0-9.]* \([0-9]*\).*/\1/p' "$1.head"; }
    header_of() { grep -i "^$2:" "$1.head" | head -1 | cut -d: -f2- | sed 's/^ //'; }

    raw_exchange /assets/app.js '' "${RANGE_WORK}/whole"
    SIZE=$(wc -c < "${RANGE_WORK}/whole.body" | tr -d ' ')
    ETAG=$(header_of "${RANGE_WORK}/whole" ETag)
    echo "whole_status=$(status_of "${RANGE_WORK}/whole")"
    echo "accept_ranges=$(header_of "${RANGE_WORK}/whole" Accept-Ranges)"

    raw_exchange /assets/app.js 'Range: bytes=10-19\r\n' "${RANGE_WORK}/single"
    tail -c +11 "${RANGE_WORK}/whole.body" | head -c 10 > "${RANGE_WORK}/single.expected"
    echo "single_status=$(status_of "${RANGE_WORK}/single")"
    echo "single_range_ok=$([ "bytes 10-19/${SIZE}" = "$(header_of "${RANGE_WORK}/single" Content-Range)" ] && echo 1 || echo 0)"
    echo "single_bytes_ok=$(cmp -s "${RANGE_WORK}/single.body" "${RANGE_WORK}/single.expected" && echo 1 || echo 0)"

    raw_exchange /assets/app.js 'Range: bytes=0-4,1000-1004\r\n' "${RANGE_WORK}/multi"
    echo "multi_status=$(status_of "${RANGE_WORK}/multi")"
    echo "multi_type_ok=$(header_of "${RANGE_WORK}/multi" Content-Type | grep -q '^multipart/byteranges; boundary=' && echo 1 || echo 0)"
    echo "multi_parts=$(tr -d '\r' < "${RANGE_WORK}/multi.body" | grep -ac "^Content-Range: bytes [0-9]*-[0-9]*/${SIZE}$")"

    raw_exchange /assets/app.js "Range: bytes=${SIZE}-\r\n" "${RANGE_WORK}/unsatisfiable"
    echo "unsatisfiable_status=$(status_of "${RANGE_WORK}/unsatisfiable")"
    echo "unsatisfiable_range_ok=$([ "bytes */${SIZE}" = "$(header_of "${RANGE_WORK}/unsatisfiable" Content-Range)" ] && echo 1 || echo 0)"

    raw_exchange /assets/app.js 'Range: bytes=0-9\r\nIf-Range: "stale"\r\n' "${RANGE_WORK}/stale"
    raw_exchange /assets/app.js "Range: bytes=0-9\r\nIf-Range: ${ETAG}\r\n" "${RANGE_WORK}/fresh"
    echo "stale_status=$(status_of "${RANGE_WORK}/stale")"
    echo "stale_length_ok=$([ "${SIZE}" = "$(header_of "${RANGE_WORK}/stale" Content-Length)" ] && echo 1 || echo 0)"
    echo "fresh_status=$(status_of "${RANGE_WORK}/fresh")"

    for index in $(seq 1 120); do echo "melody static range probe line ${index}"; done > "${PROBE_PATH}"
    gzip -9 -n -c "${PROBE_PATH}" > "${PROBE_PATH}.gz"
    raw_exchange /assets/e2e-range-probe.txt 'Accept-Encoding: gzip\r\nRange: bytes=0-15\r\n' "${RANGE_WORK}/coded"
    raw_exchange /assets/e2e-range-probe.txt 'Range: bytes=0-15\r\n' "${RANGE_WORK}/identity"
    echo "coded_status=$(status_of "${RANGE_WORK}/coded")"
    echo "coded_encoding=$(header_of "${RANGE_WORK}/coded" Content-Encoding)"
    echo "coded_etag_ok=$(header_of "${RANGE_WORK}/coded" ETag | grep -q -- '-gzip"$' && echo 1 || echo 0)"
    echo "coded_bytes_ok=$(head -c 16 "${PROBE_PATH}.gz" | cmp -s - "${RANGE_WORK}/coded.body" && echo 1 || echo 0)"
    echo "identity_bytes_ok=$(head -c 16 "${PROBE_PATH}" | cmp -s - "${RANGE_WORK}/identity.body" && echo 1 || echo 0)"
    echo "identity_encoding=$(header_of "${RANGE_WORK}/identity" Content-Encoding)"
SNIPPET

# every section of this stack drives the supervised example, so an empty base url fails the five checks naming
# the key rather than reading the output the previous section left
if [[ -n "${EXAMPLE_V4_BASE_URL}" ]]; then
    run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "${V4_STATIC_RANGE_SCRIPT}"
    V4_STATIC_RANGE_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
else
    V4_STATIC_RANGE_STRING="not run: EXAMPLE_V4_BASE_URL is empty"
fi

if grep -qx 'whole_status=200' <<<"${V4_STATIC_RANGE_STRING}" && grep -qx 'accept_ranges=bytes' <<<"${V4_STATIC_RANGE_STRING}" \
    && grep -qx 'single_status=206' <<<"${V4_STATIC_RANGE_STRING}" && grep -qx 'single_range_ok=1' <<<"${V4_STATIC_RANGE_STRING}" && grep -qx 'single_bytes_ok=1' <<<"${V4_STATIC_RANGE_STRING}"; then
    check_pass "Range: bytes=10-19 on /assets/app.js answers 206 with its Content-Range and the ten bytes of the whole download"
else
    check_fail "the single range on /assets/app.js was not answered 206 with the downloaded bytes: ${V4_STATIC_RANGE_STRING:0:600}"
fi

if grep -qx 'multi_status=206' <<<"${V4_STATIC_RANGE_STRING}" && grep -qx 'multi_type_ok=1' <<<"${V4_STATIC_RANGE_STRING}" && grep -qx 'multi_parts=2' <<<"${V4_STATIC_RANGE_STRING}"; then
    check_pass "Range: bytes=0-4,1000-1004 answers a multipart/byteranges 206 carrying two Content-Range parts"
else
    check_fail "the two-range request was not answered as multipart/byteranges with two parts: ${V4_STATIC_RANGE_STRING:0:600}"
fi

if grep -qx 'unsatisfiable_status=416' <<<"${V4_STATIC_RANGE_STRING}" && grep -qx 'unsatisfiable_range_ok=1' <<<"${V4_STATIC_RANGE_STRING}"; then
    check_pass "a range starting at the file's size answers 416 with Content-Range: bytes */<size>"
else
    check_fail "the unsatisfiable range was not answered 416 naming the size: ${V4_STATIC_RANGE_STRING:0:600}"
fi

if grep -qx 'stale_status=200' <<<"${V4_STATIC_RANGE_STRING}" && grep -qx 'stale_length_ok=1' <<<"${V4_STATIC_RANGE_STRING}" && grep -qx 'fresh_status=206' <<<"${V4_STATIC_RANGE_STRING}"; then
    check_pass "a stale If-Range answers the whole file and the entity tag just read admits the range"
else
    check_fail "If-Range was not compared against the sent entity tag: ${V4_STATIC_RANGE_STRING:0:600}"
fi

if grep -qx 'coded_status=206' <<<"${V4_STATIC_RANGE_STRING}" && grep -qx 'coded_encoding=gzip' <<<"${V4_STATIC_RANGE_STRING}" && grep -qx 'coded_etag_ok=1' <<<"${V4_STATIC_RANGE_STRING}" \
    && grep -qx 'coded_bytes_ok=1' <<<"${V4_STATIC_RANGE_STRING}" && grep -qx 'identity_bytes_ok=1' <<<"${V4_STATIC_RANGE_STRING}" && grep -qx 'identity_encoding=' <<<"${V4_STATIC_RANGE_STRING}"; then
    check_pass "a range over a precompressed .gz sibling answers the sibling's first bytes under Content-Encoding gzip and a -gzip entity tag, and the identity bytes without Accept-Encoding"
else
    check_fail "the range over the precompressed sibling was not the sibling's bytes: ${V4_STATIC_RANGE_STRING:0:600}"
fi

check_section_end "V4 STATIC RANGE" "${TAG_VALIDATE}" "e2e"

# ---------------------------------------------------------------------------------------------------
# V4 BOOT CONFIGURATION — the runtime mode flag, the .env artifacts and their grammar, read from a built binary
# ---------------------------------------------------------------------------------------------------

check_section_start "V4 BOOT CONFIGURATION" "${TAG_VALIDATE}" "e2e"

# one binary built into its own directory beside a copy of the example's .env (the shape of the signal section),
# so every arm below states its configuration in files it writes itself and removes before the next arm. The
# catalogue title is the vehicle for the file precedence and the percent grammar because app:info prints it
# (catalog_report), so the value read back is the one the booted application resolved, not a listing of the
# parameter table. The http arm runs on 18095 (18089 is the signal section's, 18092 the teardown budget section's).
# --mode=http is driven over MELODY_DEFAULT_MODE=cli, where the bare binary prints its usage and exits: only
# the flag, not the configured default, can explain a process that then serves /health.
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "WORK_DIRECTORY=/tmp/example-v4-boot-e2e
    EMPTY_DIRECTORY=/tmp/example-v4-boot-empty-e2e
    rm -rf \"\${WORK_DIRECTORY}\" \"\${EMPTY_DIRECTORY}\"
    mkdir -p \"\${WORK_DIRECTORY}\" \"\${EMPTY_DIRECTORY}\"
    if ! go build -o \"\${WORK_DIRECTORY}/example-boot\" . >/tmp/example-v4-boot-build.log 2>&1; then
        echo build_failed=1
        cat /tmp/example-v4-boot-build.log
        exit 0
    fi
    cp .env \"\${WORK_DIRECTORY}/.env\"
    cp -r public \"\${WORK_DIRECTORY}/public\"
    cp \"\${WORK_DIRECTORY}/example-boot\" \"\${EMPTY_DIRECTORY}/example-boot\"
    cp -r public \"\${EMPTY_DIRECTORY}/public\"
    : > \"\${EMPTY_DIRECTORY}/.env\"
    cd \"\${WORK_DIRECTORY}\" || exit 1
    ./example-boot --mode=cli app:info >/tmp/example-v4-boot.log 2>&1
    echo \"mode_cli_exit=\$?\"
    ./example-boot --mode=bogus app:info >/tmp/example-v4-boot.log 2>&1
    echo \"mode_bogus_exit=\$?\"
    if grep -q 'invalid mode: --mode is a runtime flag' /tmp/example-v4-boot.log; then echo mode_bogus_named=1; else echo mode_bogus_named=0; fi
    printf 'MELODY_DEFAULT_MODE=cli\nAPP_HTTP_ADDRESS=:18095\nAPP_JWT_SECRET=stack-chosen-signing-secret-of-its-own\n' > .env.local
    ./example-boot >/tmp/example-v4-boot.log 2>&1
    echo \"default_cli_exit=\$?\"
    ./example-boot --mode=http >/tmp/example-v4-boot-http.log 2>&1 &
    APP_PID=\$!
    READY=0
    for _ in \$(seq 1 150); do
        if wget -q -O /dev/null http://127.0.0.1:18095/health 2>/dev/null; then
            READY=1
            break
        fi
        if ! kill -0 \${APP_PID} 2>/dev/null; then
            break
        fi
        sleep 0.2
    done
    echo \"mode_http_ready=\${READY}\"
    OWN_TOKEN=\$(./example-boot auth:token --user user-1 --role ROLE_USER 2>/dev/null | grep -oE '[A-Za-z0-9_-]+[.][A-Za-z0-9_-]+[.][A-Za-z0-9_-]+' | tail -1)
    COMMITTED_TOKEN=\$(\"\${EMPTY_DIRECTORY}/example-boot\" auth:token --user user-1 --role ROLE_USER 2>/dev/null | grep -oE '[A-Za-z0-9_-]+[.][A-Za-z0-9_-]+[.][A-Za-z0-9_-]+' | tail -1)
    OWN_STATUS=\$(wget -q -S -O /dev/null --header=\"Authorization: Bearer \${OWN_TOKEN}\" http://127.0.0.1:18095/secure/me/ 2>&1 | sed -n 's/^ *HTTP\/[0-9.]* \([0-9]*\).*/\1/p' | head -1)
    COMMITTED_STATUS=\$(wget -q -S -O /dev/null --header=\"Authorization: Bearer \${COMMITTED_TOKEN}\" http://127.0.0.1:18095/secure/me/ 2>&1 | sed -n 's/^ *HTTP\/[0-9.]* \([0-9]*\).*/\1/p' | head -1)
    echo \"jwt_own_status=\${OWN_STATUS}\"
    echo \"jwt_committed_status=\${COMMITTED_STATUS}\"
    kill -INT \${APP_PID} 2>/dev/null || true
    for _ in \$(seq 1 150); do
        if ! kill -0 \${APP_PID} 2>/dev/null; then
            break
        fi
        sleep 0.2
    done
    kill -KILL \${APP_PID} 2>/dev/null || true
    wait \${APP_PID} 2>/dev/null || true
    rm -f .env.local
    printf 'APP_CATALOG_TITLE=FromEnvDev\n' > .env.dev
    ./example-boot app:info 2>/dev/null | grep -o 'catalog_report: [^:]*' | sed 's/^/env_dev_/'
    printf 'APP_CATALOG_TITLE=FromEnvDevLocal\n' > .env.dev.local
    ./example-boot app:info 2>/dev/null | grep -o 'catalog_report: [^:]*' | sed 's/^/env_dev_local_/'
    rm -f .env.dev .env.dev.local
    printf 'MELODY_ENV=\n' > .env.local
    ./example-boot app:info >/tmp/example-v4-boot.log 2>&1
    echo \"empty_env_name_exit=\$?\"
    if grep -q 'environment may not be empty' /tmp/example-v4-boot.log; then echo empty_env_name_named=1; else echo empty_env_name_named=0; fi
    printf 'APP_CATALOG_TITLE=50%%%%\n' > .env.local
    ./example-boot app:info 2>/dev/null | grep -o 'catalog_report: [^:]*' | sed 's/^/percent_/'
    printf 'APP_CATALOG_TITLE=%%env(A))%%\n' > .env.local
    ./example-boot app:info >/tmp/example-v4-boot.log 2>&1
    echo \"malformed_exit=\$?\"
    if grep -q 'malformed environment placeholder' /tmp/example-v4-boot.log; then echo malformed_named=1; else echo malformed_named=0; fi
    rm -f .env.local
    rm -f var/log/dev.log
    MYSQL_HOST=nope ./example-boot debug:parameters --format=json 2>/dev/null | tr -d ' \n\t' | grep -o '\"environmentKey\":\"MYSQL_HOST\"[^}]*' | head -1 | sed 's/^/process_env_parameter=/'
    if grep -q 'process environment variable is ignored.*\"environmentVariable\":\"MYSQL_HOST\"' var/log/dev.log 2>/dev/null; then echo process_env_warned=1; else echo process_env_warned=0; fi
    printf 'MELODY_ENV=prod\n' > .env.local
    ./example-boot debug:router --limit=1 >/tmp/example-v4-boot.log 2>&1
    echo \"prod_missing_secret_exit=\$?\"
    if grep -q 'framework secret is required outside development' /tmp/example-v4-boot.log && grep -q 'MELODY_SECRET' /tmp/example-v4-boot.log; then echo prod_missing_secret_named=1; else echo prod_missing_secret_named=0; fi
    printf 'MELODY_ENV=prod\nMELODY_SECRET=stack-chosen-framework-secret-of-its-own\n' > .env.local
    ./example-boot debug:router --limit=1 >/tmp/example-v4-boot.log 2>&1
    echo \"prod_committed_encrypt_exit=\$?\"
    if grep -q 'APP_ENCRYPT_KEYS holds the development value' /tmp/example-v4-boot.log; then echo prod_committed_encrypt_named=1; else echo prod_committed_encrypt_named=0; fi
    if grep -q 'melody-example-cipher-key' /tmp/example-v4-boot.log; then echo prod_committed_encrypt_leaked=1; else echo prod_committed_encrypt_leaked=0; fi
    printf 'MELODY_ENV=prod\nMELODY_SECRET=stack-chosen-framework-secret-of-its-own\nAPP_ENCRYPT_KEYS=stack-1:stack-chosen-production-key-32by\nAPP_ENCRYPT_CURRENT_KEY=stack-1\n' > .env.local
    ./example-boot debug:router --limit=1 >/tmp/example-v4-boot.log 2>&1
    echo \"prod_committed_jwt_exit=\$?\"
    if grep -q 'APP_JWT_SECRET holds the development value' /tmp/example-v4-boot.log; then echo prod_committed_jwt_named=1; else echo prod_committed_jwt_named=0; fi
    if grep -q 'melody-example-signing-secret' /tmp/example-v4-boot.log; then echo prod_committed_jwt_leaked=1; else echo prod_committed_jwt_leaked=0; fi
    printf 'MELODY_ENV=prod\nMELODY_SECRET=stack-chosen-framework-secret-of-its-own\nAPP_ENCRYPT_KEYS=stack-1:stack-chosen-production-key-32by\nAPP_ENCRYPT_CURRENT_KEY=stack-1\nAPP_JWT_SECRET=stack-chosen-signing-secret-of-its-own\nAPP_JWT_PREVIOUS_SECRET=stack-chosen-previous-secret-of-its-own\nAPP_INTERNAL_AUTH_SECRET=stack-chosen-internal-secret-of-its-own\nAPP_METRICS_TOKEN=stack-chosen-metrics-scrape-token-of-its-own\n' > .env.local
    ./example-boot debug:container >/tmp/example-v4-boot.log 2>&1
    echo \"prod_debug_container_exit=\$?\"
    if grep -q 'cli command not found' /tmp/example-v4-boot.log; then echo prod_debug_container_named=1; else echo prod_debug_container_named=0; fi
    ./example-boot debug:router --limit=1 >/tmp/example-v4-boot.log 2>&1
    echo \"prod_debug_router_exit=\$?\"
    printf 'MELODY_HTTP_ADDRESS=:18096\n' > .env.local
    ./example-boot app:info >/tmp/example-v4-boot.log 2>&1
    echo \"melody_http_address_exit=\$?\"
    if grep -q 'MELODY_HTTP_ADDRESS is set and reads nothing' /tmp/example-v4-boot.log; then echo melody_http_address_named=1; else echo melody_http_address_named=0; fi
    printf 'MELODY_ENV=prod\nMELODY_SECRET=stack-chosen-framework-secret-of-its-own\nAPP_ENCRYPT_KEYS=stack-1:stack-chosen-production-key-32by\nAPP_ENCRYPT_CURRENT_KEY=stack-1\nAPP_JWT_SECRET=stack-chosen-signing-secret-of-its-own\nAPP_JWT_PREVIOUS_SECRET=stack-chosen-previous-secret-of-its-own\n' > .env.local
    ./example-boot debug:router --limit=1 >/tmp/example-v4-boot.log 2>&1
    echo \"prod_committed_internal_exit=\$?\"
    if grep -q 'APP_INTERNAL_AUTH_SECRET holds the development value' /tmp/example-v4-boot.log && ! grep -q 'melody-example-internal-shared-secret' /tmp/example-v4-boot.log; then echo prod_committed_internal_named=1; else echo prod_committed_internal_named=0; fi
    printf 'MELODY_ENV=prod\nMELODY_SECRET=stack-chosen-framework-secret-of-its-own\nAPP_ENCRYPT_KEYS=stack-1:stack-chosen-production-key-32by\nAPP_ENCRYPT_CURRENT_KEY=stack-1\nAPP_JWT_SECRET=stack-chosen-signing-secret-of-its-own\nAPP_JWT_PREVIOUS_SECRET=stack-chosen-previous-secret-of-its-own\nAPP_INTERNAL_AUTH_SECRET=stack-chosen-internal-secret-of-its-own\n' > .env.local
    ./example-boot debug:router --limit=1 >/tmp/example-v4-boot.log 2>&1
    echo \"prod_committed_metrics_exit=\$?\"
    if grep -q 'APP_METRICS_TOKEN holds the development value' /tmp/example-v4-boot.log && ! grep -q 'melody-example-metrics-scrape-token' /tmp/example-v4-boot.log; then echo prod_committed_metrics_named=1; else echo prod_committed_metrics_named=0; fi
    printf 'MELODY_ENV=prod\nMELODY_SECRET=stack-chosen-framework-secret-of-its-own\nAPP_ENCRYPT_KEYS=stack-1:stack-chosen-production-key-32by\nAPP_ENCRYPT_CURRENT_KEY=stack-1\nAPP_JWT_SECRET=stack-chosen-signing-secret-of-its-own\nAPP_JWT_PREVIOUS_SECRET=stack-chosen-previous-secret-of-its-own\nAPP_INTERNAL_AUTH_SECRET=stack-chosen-internal-secret-of-its-own\nAPP_METRICS_TOKEN=\n' > .env.local
    rm -f var/log/prod.log
    ./example-boot debug:router --limit=1 >/tmp/example-v4-boot.log 2>&1
    echo \"prod_empty_metrics_exit=\$?\"
    echo \"prod_empty_metrics_warned=\$(grep -c 'example.metrics.public' var/log/prod.log 2>/dev/null)\"
    printf 'MELODY_ENV=prod\nMELODY_SECRET=stack-chosen-framework-secret-of-its-own\nAPP_ENCRYPT_KEYS=stack-1:stack-chosen-production-key-32by\nAPP_ENCRYPT_CURRENT_KEY=stack-1\nAPP_JWT_SECRET=short\nAPP_JWT_PREVIOUS_SECRET=stack-chosen-previous-secret-of-its-own\n' > .env.local
    ./example-boot debug:router --limit=1 >/tmp/example-v4-boot.log 2>&1
    echo \"short_jwt_exit=\$?\"
    if grep -q 'jwt secret is shorter than its minimum' /tmp/example-v4-boot.log; then echo short_jwt_named=1; else echo short_jwt_named=0; fi
    printf 'MYSQL_DATABASE=nope\n' > .env.local
    timeout 60 ./example-boot product:list >/tmp/example-v4-boot.log 2>&1
    echo \"missing_database_exit=\$?\"
    if grep -q 'the catalogue database at mysql:3306/nope could not be opened' /tmp/example-v4-boot.log; then echo missing_database_emergency=1; else echo missing_database_emergency=0; fi
    if grep -q '^melody: exiting with code 1 after unrecovered error: the catalogue database' /tmp/example-v4-boot.log; then echo missing_database_certified=1; else echo missing_database_certified=0; fi
    if grep -q 'goroutine 1 \[running\]' /tmp/example-v4-boot.log; then echo missing_database_dumped=1; else echo missing_database_dumped=0; fi
    rm -f .env.local
    printf 'PGSQL_DATABASE=nope\nAPP_HTTP_ADDRESS=:18095\nAPP_SESSION_STORAGE=file\nMELODY_LOG_ROTATE_MAX_BYTES=unlimited\nMELODY_LOG_ROTATE_MAX_AGE=unlimited\n' > .env.local
    rm -rf var/log
    ./example-boot --mode=http >/tmp/example-v4-boot-http.log 2>&1 &
    APP_PID=\$!
    READY=0
    for _ in \$(seq 1 150); do
        if wget -q -O /dev/null http://127.0.0.1:18095/health 2>/dev/null; then
            READY=1
            break
        fi
        if ! kill -0 \${APP_PID} 2>/dev/null; then
            break
        fi
        sleep 0.2
    done
    echo \"archive_http_ready=\${READY}\"
    COOKIE=\$(wget -q -S -O /dev/null --header='Content-Type: application/json' --post-data='{\"username\":\"editor\",\"password\":\"editor\"}' --header='Accept: application/json' http://127.0.0.1:18095/login/check/ 2>&1 | sed -n 's/^ *Set-Cookie: *\([^;]*\).*/\1/p' | head -1)
    wget -q -O /dev/null --header \"Cookie: \${COOKIE}\" --header 'Accept: application/json' --header 'X-Request-Id: claimed-by-the-e2e-client' http://127.0.0.1:18095/reports/api/history/ 2>/dev/null
    SESSION_EXPIRES_AT=\$(cat var/session/session.json var/session/session.json.journal 2>/dev/null | grep -o '\"expiresAt\":[0-9]*' | head -1 | cut -d: -f2)
    if [ -n \"\${SESSION_EXPIRES_AT}\" ]; then echo \"session_seconds_left=\$(( \${SESSION_EXPIRES_AT:0:10} - \$(date +%s) ))\"; else echo session_seconds_left=none; fi
    echo \"unbounded_ttl_warnings=\$(grep -c 'unbounded session ttl' var/log/dev.log)\"
    ACCESS_LINE=\$(grep '\"message\":\"request completed\"' var/log/dev.log | grep '\"path\":\"/reports/api/history/\"' | tail -1)
    ACCESS_ID=\$(printf '%s' \"\${ACCESS_LINE}\" | grep -o '\"requestId\":\"[^\"]*\"' | head -1)
    if printf '%s' \"\${ACCESS_LINE}\" | grep -q '\"statusCode\":500'; then echo archive_answered_500=1; else echo archive_answered_500=0; fi
    echo \"archive_error_records=\$(grep '\"message\":\"handler answered a server error\"' var/log/dev.log | grep -c \"\${ACCESS_ID:-no-access-line}\")\"
    if grep '\"message\":\"handler answered a server error\"' var/log/dev.log | grep -q 'causeChain.*database ..nope.. does not exist'; then echo archive_cause_named=1; else echo archive_cause_named=0; fi
    echo \"archive_claim_journaled=\$(grep -c 'claimed-by-the-e2e-client' var/log/dev.log)\"
    mv var/log/dev.log var/log/dev.log.1
    ROTATED_SIZE=\$(wc -c < var/log/dev.log.1)
    kill -HUP \${APP_PID}
    for _ in \$(seq 1 25); do
        wget -q -O /dev/null http://127.0.0.1:18095/health 2>/dev/null
        if [ -s var/log/dev.log ]; then
            break
        fi
        sleep 0.2
    done
    if [ -s var/log/dev.log ]; then echo hup_reopened=1; else echo hup_reopened=0; fi
    if [ \"\${ROTATED_SIZE}\" = \"\$(wc -c < var/log/dev.log.1)\" ]; then echo hup_rotated_unchanged=1; else echo hup_rotated_unchanged=0; fi
    if kill -0 \${APP_PID} 2>/dev/null; then echo hup_alive=1; else echo hup_alive=0; fi
    kill -INT \${APP_PID} 2>/dev/null || true
    for _ in \$(seq 1 150); do
        if ! kill -0 \${APP_PID} 2>/dev/null; then
            break
        fi
        sleep 0.2
    done
    kill -KILL \${APP_PID} 2>/dev/null || true
    wait \${APP_PID} 2>/dev/null || true
    rm -f .env.local
    printf 'REDIS_ADDRESS=\nAPP_HTTP_ADDRESS=:18095\nAPP_SESSION_STORAGE=file\n' > .env.local
    ./example-boot --mode=http >/tmp/example-v4-boot-http.log 2>&1 &
    APP_PID=\$!
    READY=0
    for _ in \$(seq 1 150); do
        if wget -q -O /dev/null http://127.0.0.1:18095/health 2>/dev/null; then
            READY=1
            break
        fi
        if ! kill -0 \${APP_PID} 2>/dev/null; then
            break
        fi
        sleep 0.2
    done
    echo \"no_redis_ready=\${READY}\"
    sign_in_status() {
        wget -q -S -O /dev/null --header='Content-Type: application/json' --post-data=\"{\\\"username\\\":\\\"\$1\\\",\\\"password\\\":\\\"\$2\\\"}\" --header='Accept: application/json' http://127.0.0.1:18095/login/check/ 2>&1 | sed -n 's/^ *HTTP\/[0-9.]* \([0-9]*\).*/\1/p' | tail -1
    }
    ACCOUNT_REFUSED_COUNT=0
    for _ in \$(seq 1 10); do
        if [ \"401\" = \"\$(sign_in_status user wrong)\" ]; then ACCOUNT_REFUSED_COUNT=\$((ACCOUNT_REFUSED_COUNT + 1)); fi
    done
    echo \"no_redis_account_refused=\${ACCOUNT_REFUSED_COUNT}\"
    echo \"no_redis_account_right_password=\$(sign_in_status user user)\"
    echo \"no_redis_other_account=\$(sign_in_status editor wrong)\"
    REFUSED_COUNT=0
    LAST_STATUS=none
    for ATTEMPT in \$(seq 1 19); do
        LAST_STATUS=\$(sign_in_status \"throttle-probe-\${ATTEMPT}\" wrong)
        if [ \"401\" = \"\${LAST_STATUS}\" ]; then REFUSED_COUNT=\$((REFUSED_COUNT + 1)); fi
    done
    echo \"no_redis_login_refused=\${REFUSED_COUNT}\"
    echo \"no_redis_login_last=\${LAST_STATUS}\"
    kill -INT \${APP_PID} 2>/dev/null || true
    for _ in \$(seq 1 150); do
        if ! kill -0 \${APP_PID} 2>/dev/null; then
            break
        fi
        sleep 0.2
    done
    kill -KILL \${APP_PID} 2>/dev/null || true
    wait \${APP_PID} 2>/dev/null || true
    rm -f .env.local
    cd \"\${EMPTY_DIRECTORY}\" || exit 1
    ./example-boot --mode=http >/tmp/example-v4-boot.log 2>&1
    echo \"empty_dotenv_http_exit=\$?\"
    if grep -q 'refusing to serve on development defaults' /tmp/example-v4-boot.log; then echo empty_dotenv_http_named=1; else echo empty_dotenv_http_named=0; fi
    ./example-boot app:info >/tmp/example-v4-boot.log 2>&1
    echo \"empty_dotenv_cli_exit=\$?\"
    if grep -q 'no environment keys were loaded from the .env artifacts' /tmp/example-v4-boot.log; then echo empty_dotenv_cli_warned=1; else echo empty_dotenv_cli_warned=0; fi
    rm -rf \"\${WORK_DIRECTORY}\" \"\${EMPTY_DIRECTORY}\" /tmp/example-v4-boot.log /tmp/example-v4-boot-http.log /tmp/example-v4-boot-build.log"
V4_BOOT_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

printf '%s\n' "${V4_BOOT_OUTPUT_STRING}"

v4_boot_output_has() {
    grep -qx "${1}" <<<"${V4_BOOT_OUTPUT_STRING}"
}

v4_boot_output_value() {
    printf '%s' "${V4_BOOT_OUTPUT_STRING}" | grep -o "^${1}=.*" | head -1 || true
}

if v4_boot_output_has 'build_failed=1'; then
    check_fail "the example did not build, so the boot configuration was not exercised"
else
    if v4_boot_output_has 'mode_cli_exit=0'; then
        check_pass "--mode=cli ahead of the command runs app:info and exits zero"
    else
        check_fail "--mode=cli app:info did not exit zero ($(v4_boot_output_value mode_cli_exit))"
    fi

    if v4_boot_output_has 'mode_bogus_exit=1' && v4_boot_output_has 'mode_bogus_named=1'; then
        check_pass "--mode=bogus is refused at boot, exit 1, with the diagnostic naming the runtime flag"
    else
        check_fail "--mode=bogus was not refused with the runtime flag's diagnostic ($(v4_boot_output_value mode_bogus_exit) $(v4_boot_output_value mode_bogus_named))"
    fi

    # the default arm is the control: under MELODY_DEFAULT_MODE=cli the bare binary prints its usage and leaves,
    # so a /health answered by the next arm is the flag's doing
    if v4_boot_output_has 'default_cli_exit=0' && v4_boot_output_has 'mode_http_ready=1'; then
        check_pass "--mode=http serves /health over a configured cli default, where the bare binary exits after its usage"
    else
        check_fail "--mode=http did not serve over a cli default ($(v4_boot_output_value default_cli_exit) $(v4_boot_output_value mode_http_ready))"
    fi

    # the http arm runs with an APP_JWT_SECRET of its own: a bearer token minted by the empty-env binary, which
    # signs with the development value .env commits, is refused, and one minted with the configured secret is
    # served, so the token firewall verifies with the configuration and not with a constant compiled in
    if v4_boot_output_has 'jwt_own_status=200' && v4_boot_output_has 'jwt_committed_status=401'; then
        check_pass "with APP_JWT_SECRET of its own the token firewall serves its own token (200) and refuses one signed with the committed development secret (401)"
    else
        check_fail "the token firewall did not verify with the configured secret ($(v4_boot_output_value jwt_own_status) $(v4_boot_output_value jwt_committed_status))"
    fi

    if v4_boot_output_has 'empty_dotenv_http_exit=1' && v4_boot_output_has 'empty_dotenv_http_named=1'; then
        check_pass "an empty .env refuses the http boot, exit 1, rather than serve on development defaults"
    else
        check_fail "an empty .env did not refuse the http boot on its parameters ($(v4_boot_output_value empty_dotenv_http_exit) $(v4_boot_output_value empty_dotenv_http_named))"
    fi

    # the refusal is not the http server's: a console command refuses on the same parameters, and says why
    if v4_boot_output_has 'empty_dotenv_cli_exit=1' && v4_boot_output_has 'empty_dotenv_cli_warned=1'; then
        check_pass "an empty .env refuses a console command as well, warning that no key was loaded from the .env artifacts"
    else
        check_fail "an empty .env did not refuse the console command with the no-keys warning ($(v4_boot_output_value empty_dotenv_cli_exit) $(v4_boot_output_value empty_dotenv_cli_warned))"
    fi

    if v4_boot_output_has 'env_dev_catalog_report: FromEnvDev'; then
        check_pass ".env.dev overrides .env under MELODY_ENV=dev (catalog_report FromEnvDev)"
    else
        check_fail ".env.dev did not override .env ($(v4_boot_output_value env_dev_catalog_report))"
    fi

    if v4_boot_output_has 'env_dev_local_catalog_report: FromEnvDevLocal'; then
        check_pass ".env.dev.local overrides .env.dev (catalog_report FromEnvDevLocal)"
    else
        check_fail ".env.dev.local did not override .env.dev ($(v4_boot_output_value env_dev_local_catalog_report))"
    fi

    if v4_boot_output_has 'empty_env_name_exit=1' && v4_boot_output_has 'empty_env_name_named=1'; then
        check_pass "an empty MELODY_ENV is refused at boot, naming the empty environment"
    else
        check_fail "an empty MELODY_ENV was not refused ($(v4_boot_output_value empty_env_name_exit) $(v4_boot_output_value empty_env_name_named))"
    fi

    if v4_boot_output_has 'percent_catalog_report: 50%'; then
        check_pass "%% in a .env value resolves to one literal percent sign (catalog_report 50%)"
    else
        check_fail "%% did not resolve to a literal percent sign ($(v4_boot_output_value percent_catalog_report))"
    fi

    if v4_boot_output_has 'malformed_exit=1' && v4_boot_output_has 'malformed_named=1'; then
        check_pass "a malformed %env( placeholder refuses the boot, naming the malformed placeholder"
    else
        check_fail "a malformed %env( placeholder was not refused ($(v4_boot_output_value malformed_exit) $(v4_boot_output_value malformed_named))"
    fi

    # the warning alone would also appear if the process value had been APPLIED and then reported, so the value the
    # parameter table holds is read beside it
    if v4_boot_output_has 'process_env_warned=1'; then
        check_pass "a process environment variable shadowing a .env key is logged as ignored, naming MYSQL_HOST"
    else
        check_fail "the ignored process environment variable was not logged ($(v4_boot_output_value process_env_warned))"
    fi

    if grep -q '"value":"mysql"' <<<"$(v4_boot_output_value process_env_parameter)"; then
        check_pass "MYSQL_HOST keeps the .env value (mysql) while the process environment says nope"
    else
        check_fail "MYSQL_HOST did not keep the .env value ($(v4_boot_output_value process_env_parameter))"
    fi

    # outside development the framework secret has no default, so a production boot without MELODY_SECRET refuses
    # naming the key before the example's own credentials are read
    if v4_boot_output_has 'prod_missing_secret_exit=1' && v4_boot_output_has 'prod_missing_secret_named=1'; then
        check_pass "under MELODY_ENV=prod a missing MELODY_SECRET refuses the boot (exit 1), naming the key"
    else
        check_fail "a production boot without MELODY_SECRET was not refused ($(v4_boot_output_value prod_missing_secret_exit) $(v4_boot_output_value prod_missing_secret_named))"
    fi

    # outside development the credentials .env commits are public, so a production boot holding one refuses by the
    # key's name before anything is built, and the refusal carries no byte of the value; the encrypt keys are read
    # first, the signing secret after them, and the arm below with values of its own is the one that boots
    if v4_boot_output_has 'prod_committed_encrypt_exit=1' && v4_boot_output_has 'prod_committed_encrypt_named=1' && v4_boot_output_has 'prod_committed_encrypt_leaked=0' && v4_boot_output_has 'prod_committed_jwt_exit=1' && v4_boot_output_has 'prod_committed_jwt_named=1' && v4_boot_output_has 'prod_committed_jwt_leaked=0'; then
        check_pass "under MELODY_ENV=prod a committed APP_ENCRYPT_KEYS and then a committed APP_JWT_SECRET refuse the boot by name (exit 1), with no byte of the value in the record"
    else
        check_fail "a production boot did not refuse the committed credentials by name ($(v4_boot_output_value prod_committed_encrypt_exit) $(v4_boot_output_value prod_committed_encrypt_named) $(v4_boot_output_value prod_committed_encrypt_leaked) $(v4_boot_output_value prod_committed_jwt_exit) $(v4_boot_output_value prod_committed_jwt_named) $(v4_boot_output_value prod_committed_jwt_leaked))"
    fi

    # the debug family builds services and prints parameters, so outside development it is not registered at all,
    # while debug:router, the one that reads nothing but the route table, stays: the second arm is what makes the
    # first a filter on the environment rather than a broken binary
    if v4_boot_output_has 'prod_debug_container_exit=2' && v4_boot_output_has 'prod_debug_container_named=1' && v4_boot_output_has 'prod_debug_router_exit=0'; then
        check_pass "under MELODY_ENV=prod debug:container is not a command (exit 2) while debug:router still answers"
    else
        check_fail "the debug family was not filtered outside development ($(v4_boot_output_value prod_debug_container_exit) $(v4_boot_output_value prod_debug_container_named) $(v4_boot_output_value prod_debug_router_exit))"
    fi

    # the fourth major refuses what the third read: a .env line setting the kernel's own address key reads nothing,
    # since the example overrides it with APP_HTTP_ADDRESS, and the boot says so rather than serving on another port
    if v4_boot_output_has 'melody_http_address_exit=1' && v4_boot_output_has 'melody_http_address_named=1'; then
        check_pass "a .env line setting MELODY_HTTP_ADDRESS refuses the boot, exit 1, naming the key that reads nothing"
    else
        check_fail "MELODY_HTTP_ADDRESS was not refused ($(v4_boot_output_value melody_http_address_exit) $(v4_boot_output_value melody_http_address_named))"
    fi

    # outside development every committed secret refuses the boot by name, the internal-call secret and the metrics
    # token after the encrypt keys and the jwt secret, with no byte of the value in the record
    if v4_boot_output_has 'prod_committed_internal_exit=1' && v4_boot_output_has 'prod_committed_internal_named=1' \
        && v4_boot_output_has 'prod_committed_metrics_exit=1' && v4_boot_output_has 'prod_committed_metrics_named=1'; then
        check_pass "under MELODY_ENV=prod a committed APP_INTERNAL_AUTH_SECRET and then a committed APP_METRICS_TOKEN refuse the boot by name, without the value"
    else
        check_fail "a committed internal secret or metrics token was not refused by name ($(v4_boot_output_value prod_committed_internal_exit) $(v4_boot_output_value prod_committed_internal_named) $(v4_boot_output_value prod_committed_metrics_exit) $(v4_boot_output_value prod_committed_metrics_named))"
    fi

    # an empty metrics token outside development leaves /metrics public: the boot goes on and warns about it
    if v4_boot_output_has 'prod_empty_metrics_exit=0' && [[ "$(v4_boot_output_value prod_empty_metrics_warned)" =~ ^prod_empty_metrics_warned=[1-9][0-9]*$ ]]; then
        check_pass "under MELODY_ENV=prod an empty APP_METRICS_TOKEN boots with the example.metrics.public warning in the journal"
    else
        check_fail "an empty metrics token outside development was not warned about ($(v4_boot_output_value prod_empty_metrics_exit) $(v4_boot_output_value prod_empty_metrics_warned))"
    fi

    if v4_boot_output_has 'short_jwt_exit=1' && v4_boot_output_has 'short_jwt_named=1'; then
        check_pass "a jwt secret shorter than the 32 bytes HS256 asks for refuses the boot, naming the minimum"
    else
        check_fail "a short jwt secret was not refused ($(v4_boot_output_value short_jwt_exit) $(v4_boot_output_value short_jwt_named))"
    fi

    # the example opens its catalogue at the first resolution of its handle, so a catalogue that cannot be opened is
    # refused by the first command that reads it: the refusal names the database and its location and ends in the exit
    # line of a refusal inside Run, with exit 1, rather than a goroutine dump and exit 2
    if v4_boot_output_has 'missing_database_exit=1' && v4_boot_output_has 'missing_database_emergency=1' && v4_boot_output_has 'missing_database_certified=1' && v4_boot_output_has 'missing_database_dumped=0'; then
        check_pass "a catalogue that cannot be opened refuses the first command that reads it with exit 1, naming the database and its location, and the exit line, no goroutine dump"
    else
        check_fail "the refused catalogue did not end in a recorded exit ($(v4_boot_output_value missing_database_exit) $(v4_boot_output_value missing_database_emergency) $(v4_boot_output_value missing_database_certified) $(v4_boot_output_value missing_database_dumped))"
    fi

    # a 500 a door answers through the presenter is journaled by the presenter and marked logged, so the kernel files no
    # second record: the one record is read by the request id of the access line that answered 500, and its chain
    # carries the driver's refusal of the missing archive database
    if v4_boot_output_has 'archive_http_ready=1' && v4_boot_output_has 'archive_answered_500=1' && v4_boot_output_has 'archive_error_records=1' && v4_boot_output_has 'archive_cause_named=1'; then
        check_pass "an archive that cannot be opened answers 500 with exactly one server error record, its cause chain naming the missing database"
    else
        check_fail "the 500 was not journaled once with its cause ($(v4_boot_output_value archive_http_ready) $(v4_boot_output_value archive_answered_500) $(v4_boot_output_value archive_error_records) $(v4_boot_output_value archive_cause_named))"
    fi

    # the request carried an X-Request-Id of the client's own; the journal ties the records by the id the kernel minted,
    # so the claim appears in none of them
    if v4_boot_output_has 'archive_answered_500=1' && v4_boot_output_has 'archive_claim_journaled=0'; then
        check_pass "the journal carries the minted request id, never the X-Request-Id the client claimed"
    else
        check_fail "the client's claimed request id reached the journal ($(v4_boot_output_value archive_claim_journaled))"
    fi

    # rename-based rotation: after the rename the process still writes the old descriptor, SIGHUP makes the serving
    # process reopen its path, and the renamed file stops growing while the fresh one takes the next request
    if v4_boot_output_has 'hup_reopened=1' && v4_boot_output_has 'hup_rotated_unchanged=1' && v4_boot_output_has 'hup_alive=1'; then
        check_pass "SIGHUP reopens the journal after a rename: a fresh file takes the next request, the renamed one stops growing, the process lives"
    else
        check_fail "SIGHUP did not reopen the journal ($(v4_boot_output_value hup_reopened) $(v4_boot_output_value hup_rotated_unchanged) $(v4_boot_output_value hup_alive))"
    fi

    # the sessions of the served process are kept in var/session/session.json and expire a day after their last
    # request: the file the sign-in above wrote is read out of band, its entry's expiry a day away, and the boot journal
    # carries no warning of an unbounded in-memory storage
    SESSION_SECONDS_LEFT_STRING="$(v4_boot_output_value session_seconds_left | sed 's/^session_seconds_left=//')"
    if [[ "${SESSION_SECONDS_LEFT_STRING}" =~ ^[0-9]+$ ]] && [[ 86000 -lt "${SESSION_SECONDS_LEFT_STRING}" ]] && [[ 86401 -gt "${SESSION_SECONDS_LEFT_STRING}" ]] && v4_boot_output_has 'unbounded_ttl_warnings=0'; then
        check_pass "the signed-in session is kept in var/session/session.json and expires a day after its request (${SESSION_SECONDS_LEFT_STRING}s left), with no unbounded-ttl warning at boot"
    else
        check_fail "the session file does not carry the day's expiry ($(v4_boot_output_value session_seconds_left) $(v4_boot_output_value unbounded_ttl_warnings))"
    fi

    # without redis both sign-in budgets are counted in the process itself: one account answers ten refused passwords
    # 401 and then 429 even to its right password, another account keeps its own budget
    if v4_boot_output_has 'no_redis_ready=1' && v4_boot_output_has 'no_redis_account_refused=10' && v4_boot_output_has 'no_redis_account_right_password=429' && v4_boot_output_has 'no_redis_other_account=401'; then
        check_pass "without redis the sign-in is throttled per account in process: ten wrong passwords answered 401, the right one next 429, another account 401"
    else
        check_fail "the sign-in is not throttled per account without redis ($(v4_boot_output_value no_redis_ready) $(v4_boot_output_value no_redis_account_refused) $(v4_boot_output_value no_redis_account_right_password) $(v4_boot_output_value no_redis_other_account))"
    fi

    # and per address: the twelve attempts above spent twelve of the address's thirty a minute, so eighteen refused
    # sign-ins on accounts of their own answer 401 and the nineteenth 429
    if v4_boot_output_has 'no_redis_ready=1' && v4_boot_output_has 'no_redis_login_refused=18' && v4_boot_output_has 'no_redis_login_last=429'; then
        check_pass "without redis the sign-in is throttled per address in process: thirty attempts answered and the thirty-first 429"
    else
        check_fail "the sign-in is not throttled per address without redis ($(v4_boot_output_value no_redis_ready) $(v4_boot_output_value no_redis_login_refused) $(v4_boot_output_value no_redis_login_last))"
    fi
fi

check_section_end "V4 BOOT CONFIGURATION" "${TAG_VALIDATE}" "e2e"


# ---------------------------------------------------------------------------------------------------
# EXCLUSIVE COMMAND — the rate refresh runs on one instance at a time
# ---------------------------------------------------------------------------------------------------

check_section_start "V4 EXCLUSIVE RATE REFRESH" "${TAG_VALIDATE}" "e2e"

# another instance holds the refresh's lock: its key is set in redis the way the locker sets it, under the
# namespace's lock prefix and the command lock's name, and a run on this instance skips with a zero exit,
# reading no provider and printing no table
V4_EXCLUSIVE_REFRESH_LOCK_KEY_STRING="melody-example-v4:lock:melody-example-v4:command:example:currency:refresh-rates"

if [[ "OK" = "$(docker_compose_no_log exec -T redis redis-cli SET "${V4_EXCLUSIVE_REFRESH_LOCK_KEY_STRING}" e2e-held NX PX 60000 </dev/null 2>/dev/null | tr -d '\r')" ]]; then
    run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . example:currency:refresh-rates > /tmp/exclusive-refresh.log 2>&1
    echo \"held_status=\$?\"
    echo \"held_table=\$(grep -c 'UPDATED' /tmp/exclusive-refresh.log 2>/dev/null || true)\"
    echo \"held_unconfigured=\$(grep -c 'no rate provider is configured' /tmp/exclusive-refresh.log 2>/dev/null || true)\"
    echo '--- held ---'
    cat /tmp/exclusive-refresh.log"
    EXCLUSIVE_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
    docker_compose_no_log exec -T redis redis-cli DEL "${V4_EXCLUSIVE_REFRESH_LOCK_KEY_STRING}" </dev/null >/dev/null 2>&1 || true

    if grep -q 'held_status=0' <<<"${EXCLUSIVE_OUTPUT_STRING}" && grep -q 'held_table=0' <<<"${EXCLUSIVE_OUTPUT_STRING}" && grep -q 'held_unconfigured=0' <<<"${EXCLUSIVE_OUTPUT_STRING}"; then
        check_pass "example:currency:refresh-rates skipped with a zero exit while another instance held its lock (a cron fleet stays green)"
    else
        check_fail "the rate refresh ran or failed while another instance held its lock (${EXCLUSIVE_OUTPUT_STRING:-<empty>})"
    fi
else
    check_fail "the rate refresh's lock key could not be taken in redis to stand for another instance"
fi

check_section_end "V4 EXCLUSIVE RATE REFRESH" "${TAG_VALIDATE}" "e2e"


# ---------------------------------------------------------------------------------------------------
# PROCESS ROLE — default, flag, .env, precedence, validation
# ---------------------------------------------------------------------------------------------------

check_section_start "V4 PROCESS ROLE RESOLUTION" "${TAG_VALIDATE}" "e2e"

# the example's .env.local belongs to the developer: the check moves it aside under a backup name and puts it
# back, and removes only a file that carries the harness's own marker line; a run killed before its trap leaves
# the marked file and the backup, which the next run's restore settles the same way
EXAMPLE_ENV_LOCAL_MARKER_STRING="# written by the e2e process-role check"

EXAMPLE_ENV_LOCAL_STALE_BACKUP_STATUS_INTEGER=3

# the dev-v4 supervisor's reflex watches the example's .env files, so every write and every restore of .env.local
# restarts the example under test: each site waits for the rebuild it triggered and for /health answered by the
# process that rebuild started, bounded, before the next check reads the served example. A host whose bind mount
# delivers no inotify into the container never triggers one, which the trigger window settles
V4_SUPERVISED_SERVICE_NAME_STRING="dev-v4"
EXAMPLE_RELOAD_TRIGGER_WINDOW_SECONDS_INTEGER=8
EXAMPLE_RELOAD_TIMEOUT_SECONDS_INTEGER=240

example_rebuild_trigger_count() {
    docker_compose_no_log logs --no-log-prefix --since "${1:?}" "${V4_SUPERVISED_SERVICE_NAME_STRING}" 2>/dev/null | grep -c '\[melody-dev\] rebuild triggered' || true
}

example_health_answers() {
    docker_compose_no_log exec -T "${E2E_SERVICE_NAME_STRING}" wget -q -O /dev/null "${EXAMPLE_V4_BASE_URL}/health" </dev/null >/dev/null 2>&1
}

# wait_for_example_reload <what changed> <unix second before the change>
wait_for_example_reload() {
    local LABEL_STRING="${1:?}"
    local SINCE_STRING="${2:?}"
    local STARTED_AT_INTEGER
    STARTED_AT_INTEGER="$(date +%s)"
    local TRIGGER_COUNT_INTEGER=0

    # the empty mode has no /health to wait on; the checks after the change fail naming the key
    if [[ -z "${EXAMPLE_V4_BASE_URL}" ]]; then
        info "after ${LABEL_STRING} no reload is waited for: EXAMPLE_V4_BASE_URL is empty"
        return 0
    fi

    while [[ "$(($(date +%s) - STARTED_AT_INTEGER))" -lt "${EXAMPLE_RELOAD_TRIGGER_WINDOW_SECONDS_INTEGER}" ]]; do
        TRIGGER_COUNT_INTEGER="$(example_rebuild_trigger_count "${SINCE_STRING}")"
        [[ "0" != "${TRIGGER_COUNT_INTEGER}" ]] && break
        sleep 1
    done

    # the newest trigger's process answers /health, and no later trigger came while it did
    while [[ "$(($(date +%s) - STARTED_AT_INTEGER))" -lt "${EXAMPLE_RELOAD_TIMEOUT_SECONDS_INTEGER}" ]]; do
        if example_health_answers; then
            sleep 1
            if [[ "${TRIGGER_COUNT_INTEGER}" == "$(example_rebuild_trigger_count "${SINCE_STRING}")" ]] && example_health_answers; then
                return 0
            fi
        fi

        TRIGGER_COUNT_INTEGER="$(example_rebuild_trigger_count "${SINCE_STRING}")"
        sleep 2
    done

    fail "after ${LABEL_STRING} the supervised example did not answer /health from a finished rebuild within ${EXAMPLE_RELOAD_TIMEOUT_SECONDS_INTEGER}s (${TRIGGER_COUNT_INTEGER} rebuilds triggered); read docker compose logs ${V4_SUPERVISED_SERVICE_NAME_STRING}"
}

# write_example_env_local <the lines after the marker, a printf format>
write_example_env_local() {
    local SINCE_STRING
    SINCE_STRING="$(date +%s)"

    docker_compose_no_log exec -T "${E2E_SERVICE_NAME_STRING}" \
        bash -c "printf '%s\n${1:?}' '${EXAMPLE_ENV_LOCAL_MARKER_STRING}' > ${V4_EXAMPLE_ENV_LOCAL_PATH_STRING}" </dev/null

    wait_for_example_reload "writing the example's .env.local" "${SINCE_STRING}"
}

backup_example_env_local() {
    local SINCE_STRING
    SINCE_STRING="$(date +%s)"
    local MOVED_STRING

    # a backup beside a .env.local the restore kept is an earlier killed run's beside the developer's newer file: neither is overwritten
    MOVED_STRING="$(docker_compose_no_log exec -T "${E2E_SERVICE_NAME_STRING}" bash -c "if [ -e '${V4_EXAMPLE_ENV_LOCAL_PATH_STRING}' ]; then if [ -e '${V4_EXAMPLE_ENV_LOCAL_PATH_STRING}.e2e-backup' ]; then exit ${EXAMPLE_ENV_LOCAL_STALE_BACKUP_STATUS_INTEGER}; fi; mv '${V4_EXAMPLE_ENV_LOCAL_PATH_STRING}' '${V4_EXAMPLE_ENV_LOCAL_PATH_STRING}.e2e-backup' && echo moved; fi" </dev/null)" || return $?

    if [[ "moved" == "${MOVED_STRING}" ]]; then
        wait_for_example_reload "moving the developer's .env.local aside" "${SINCE_STRING}"
    fi
}

restore_example_env_local() {
    local SINCE_STRING
    SINCE_STRING="$(date +%s)"
    local CHANGED_STRING

    CHANGED_STRING="$(docker_compose_no_log exec -T "${E2E_SERVICE_NAME_STRING}" bash -c "if [ -e '${V4_EXAMPLE_ENV_LOCAL_PATH_STRING}' ] && [ '${EXAMPLE_ENV_LOCAL_MARKER_STRING}' = \"\$(head -n 1 '${V4_EXAMPLE_ENV_LOCAL_PATH_STRING}')\" ]; then rm -f '${V4_EXAMPLE_ENV_LOCAL_PATH_STRING}' && echo changed; fi; if [ -e '${V4_EXAMPLE_ENV_LOCAL_PATH_STRING}.e2e-backup' ] && [ ! -e '${V4_EXAMPLE_ENV_LOCAL_PATH_STRING}' ]; then mv '${V4_EXAMPLE_ENV_LOCAL_PATH_STRING}.e2e-backup' '${V4_EXAMPLE_ENV_LOCAL_PATH_STRING}' && echo changed; fi" </dev/null || true)"

    if [[ -n "${CHANGED_STRING}" ]]; then
        wait_for_example_reload "restoring the example's .env.local" "${SINCE_STRING}"
    fi
}

# the restore's reload wait can fail, and a fail inside the trap would end it before the rotation hold is released:
# the restore runs in a subshell, the hold is released, and a failed restore still fails the run
restore_example_env_local_and_release_rotation() {
    local RESTORE_STATUS_INTEGER=0
    (restore_example_env_local) || RESTORE_STATUS_INTEGER=$?

    e2e_release_v4_journal_rotation

    if [[ "0" != "${RESTORE_STATUS_INTEGER}" ]]; then
        exit "${RESTORE_STATUS_INTEGER}"
    fi
}

# every section that writes .env.local calls this first, and again after a restore it writes past
move_example_env_local_aside() {
    restore_example_env_local

    local BACKUP_STATUS_INTEGER=0
    backup_example_env_local || BACKUP_STATUS_INTEGER=$?
    if [[ "${EXAMPLE_ENV_LOCAL_STALE_BACKUP_STATUS_INTEGER}" == "${BACKUP_STATUS_INTEGER}" ]]; then
        fail "the example's .env.local could not be moved aside: a .env.local.e2e-backup an earlier killed run left sits beside a .env.local of yours, so the run stops before it overwrites either; keep the one you want, remove the other and run again"
    elif [[ "0" != "${BACKUP_STATUS_INTEGER}" ]]; then
        fail "the example's .env.local could not be moved aside: docker exec into ${E2E_SERVICE_NAME_STRING} answered ${BACKUP_STATUS_INTEGER}, so the run stops before it writes the file"
    fi
}

trap restore_example_env_local_and_release_rotation EXIT

# a prior run killed before its EXIT trap ran (SIGKILL, host/terminal death, or a docker failure the trap
# swallows with || true) can leave MELODY_PROCESS_ROLE=web behind in .env.local on the repo bind mount, which
# would poison the default-role check below. Settle it first, then move the developer's own file aside
move_example_env_local_aside

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . app:info 2>/dev/null | grep '^process_role:'"
DEFAULT_ROLE_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
if [[ "${DEFAULT_ROLE_STRING}" = *"all"* ]]; then
    check_pass "the default process role is 'all' (${DEFAULT_ROLE_STRING})"
else
    check_fail "the default process role was ${DEFAULT_ROLE_STRING:-<empty>}, wanted 'all'"
fi

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . --role worker app:info 2>/dev/null | grep '^process_role:'"
FLAG_ROLE_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
if [[ "${FLAG_ROLE_STRING}" = *"worker"* ]]; then
    check_pass "--role worker selects the worker role (${FLAG_ROLE_STRING})"
else
    check_fail "--role worker produced ${FLAG_ROLE_STRING:-<empty>}, wanted 'worker'"
fi

# melody resolves config from .env files, never from the process environment, so the env value under test
# has to land in .env.local (which overrides .env and is git-ignored)
write_example_env_local "MELODY_PROCESS_ROLE=web\n"

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . app:info 2>/dev/null | grep '^process_role:'"
ENV_ROLE_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
if [[ "${ENV_ROLE_STRING}" = *"web"* ]]; then
    check_pass "MELODY_PROCESS_ROLE from .env selects the web role (${ENV_ROLE_STRING})"
else
    check_fail "MELODY_PROCESS_ROLE=web produced ${ENV_ROLE_STRING:-<empty>}, wanted 'web'"
fi

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . --role worker app:info 2>/dev/null | grep '^process_role:'"
PRECEDENCE_ROLE_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
if [[ "${PRECEDENCE_ROLE_STRING}" = *"worker"* ]]; then
    check_pass "an explicit --role beats MELODY_PROCESS_ROLE (${PRECEDENCE_ROLE_STRING})"
else
    check_fail "--role worker over MELODY_PROCESS_ROLE=web produced ${PRECEDENCE_ROLE_STRING:-<empty>}, wanted 'worker'"
fi

restore_example_env_local
trap e2e_release_v4_journal_rotation EXIT

# this check exists to prove the runtime FAILS CLOSED on an unsupported role, so BOTH halves are asserted:
# the process must exit non-zero (a fail-open that merely logged the diagnostic and booted with the widest
# role would satisfy the text alone), and the diagnostic must be the role validation's (any unrelated
# non-zero exit — a compile error, a missing .env — would satisfy the status alone). The exit status is
# carried out of the container explicitly: `go run` sits in a pipeline, whose status is the last command's
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . --role nonsense app:info >/tmp/role-reject.log 2>&1; echo \"role_exit_status=\$?\"; grep -c 'invalid role' /tmp/role-reject.log 2>/dev/null | sed 's/^/role_diagnostic_count=/' || true"
UNSUPPORTED_ROLE_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
UNSUPPORTED_ROLE_STATUS_STRING="$(printf '%s' "${UNSUPPORTED_ROLE_OUTPUT_STRING}" | grep -o 'role_exit_status=[0-9]*' | head -1 | cut -d= -f2 || true)"
UNSUPPORTED_ROLE_COUNT_STRING="$(printf '%s' "${UNSUPPORTED_ROLE_OUTPUT_STRING}" | grep -o 'role_diagnostic_count=[0-9]*' | head -1 | cut -d= -f2 || true)"

if [[ "${UNSUPPORTED_ROLE_STATUS_STRING:-0}" -ne 0 && "${UNSUPPORTED_ROLE_COUNT_STRING:-0}" -gt 0 ]]; then
    check_pass "an unsupported --role value fails closed: non-zero exit (${UNSUPPORTED_ROLE_STATUS_STRING}) carrying the invalid-role diagnostic"
elif [[ "${UNSUPPORTED_ROLE_STATUS_STRING:-0}" -eq 0 ]]; then
    check_fail "an unsupported --role value exited ZERO — the runtime failed open and booted with an unvalidated role (${UNSUPPORTED_ROLE_OUTPUT_STRING:-<empty>})"
else
    check_fail "an unsupported --role value exited non-zero but without the invalid-role diagnostic, so the rejection came from somewhere else (${UNSUPPORTED_ROLE_OUTPUT_STRING:-<empty>})"
fi

check_section_end "V4 PROCESS ROLE RESOLUTION" "${TAG_VALIDATE}" "e2e"


# ---------------------------------------------------------------------------------------------------
# CRON — the user-less crontab template (busybox crond / per-user crontabs)
# ---------------------------------------------------------------------------------------------------

check_section_start "V4 CRON CRONTAB-NO-USER TEMPLATE" "${TAG_VALIDATE}" "e2e"

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "rm -f /tmp/crontab-with-user; go run . melody:cron:generate --out /tmp/crontab-with-user >/dev/null 2>&1; cat /tmp/crontab-with-user 2>/dev/null"
CRONTAB_WITH_USER_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "rm -f /tmp/crontab-no-user; go run . melody:cron:generate --template crontab-no-user --out /tmp/crontab-no-user >/dev/null 2>&1; cat /tmp/crontab-no-user 2>/dev/null"
CRONTAB_NO_USER_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

if [[ "" = "${CRONTAB_NO_USER_STRING}" ]]; then
    check_fail "the crontab-no-user template produced no output"
else
    printf '%s\n' "${CRONTAB_NO_USER_STRING}"

    # an entry line starts with five schedule fields; in the user-column mode the sixth field is the user,
    # in the no-user mode it is already the command (an absolute path or an env assignment)
    WITH_USER_SIXTH_FIELD_STRING="$(awk '!/^#/ && NF >= 6 {print $6; exit}' <<<"${CRONTAB_WITH_USER_STRING}")"
    NO_USER_SIXTH_FIELD_STRING="$(awk '!/^#/ && NF >= 6 {print $6; exit}' <<<"${CRONTAB_NO_USER_STRING}")"

    if [[ "" != "${NO_USER_SIXTH_FIELD_STRING}" && "/" = "${NO_USER_SIXTH_FIELD_STRING:0:1}" ]]; then
        check_pass "crontab-no-user entries put the command where the user column would be (${NO_USER_SIXTH_FIELD_STRING})"
    else
        check_fail "crontab-no-user entries do not start the command at the sixth field (got '${NO_USER_SIXTH_FIELD_STRING}')"
    fi

    if [[ "" != "${WITH_USER_SIXTH_FIELD_STRING}" && "/" != "${WITH_USER_SIXTH_FIELD_STRING:0:1}" ]]; then
        check_pass "the default crontab template still emits the user column (${WITH_USER_SIXTH_FIELD_STRING})"
    else
        check_fail "the default crontab template lost its user column (got '${WITH_USER_SIXTH_FIELD_STRING}')"
    fi

    # the ownership marker is what --prune reads to prove a file is the generator's own; asserted on the
    # file the run just wrote, not on the command's word
    if grep -qF '# owned by melody:cron:generate' <<<"${CRONTAB_WITH_USER_STRING}"; then
        check_pass "the generated crontab carries the ownership marker"
    else
        check_fail "the generated crontab does not carry the ownership marker"
    fi

    # EntryConfig.Arguments reach the generated line: the example schedules product:list with --limit=2
    if grep -q 'product:list --limit=2' <<<"${CRONTAB_WITH_USER_STRING}"; then
        check_pass "EntryConfig.Arguments reach the generated crontab line (product:list --limit=2)"
    else
        check_fail "EntryConfig.Arguments did not reach the generated crontab line"
    fi
fi

# --prune reconciles dir(--out): a stale file the marker proves ours is emptied down to its header, and
# the operator's own file beside it is untouched — both read back from the directory afterwards, which is
# what proves the sweep, not the command's report of it
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "rm -rf /tmp/cron-prune-band && mkdir -p /tmp/cron-prune-band; go run . melody:cron:generate --out /tmp/cron-prune-band/stale.crontab >/dev/null 2>&1; printf '# written by the operator\n*/5 * * * * root /usr/local/bin/backup\n' > /tmp/cron-prune-band/operator.crontab; go run . melody:cron:generate --out /tmp/cron-prune-band/crontab --prune >/dev/null 2>&1; cat /tmp/cron-prune-band/stale.crontab 2>/dev/null"
PRUNED_STALE_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

if grep -qF '# owned by melody:cron:generate' <<<"${PRUNED_STALE_STRING}" && ! grep -q 'product:list' <<<"${PRUNED_STALE_STRING}"; then
    check_pass "--prune emptied the stale destination down to its marker-carrying header"
else
    check_fail "--prune left the stale destination running or destroyed its marker"
fi

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "cat /tmp/cron-prune-band/operator.crontab 2>/dev/null"
OPERATOR_FILE_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

if grep -q '/usr/local/bin/backup' <<<"${OPERATOR_FILE_STRING}"; then
    check_pass "--prune left the operator's unowned file untouched"
else
    check_fail "--prune touched a file it cannot prove it wrote"
fi

# the ownership line names the APPLICATION, not just the command: the line is read back off the file the run
# wrote, as the exact line the sweep asks for, under the cli name the example declares in its .env
if grep -qxF '# owned by melody:cron:generate for melody-example' <<<"${CRONTAB_WITH_USER_STRING}"; then
    check_pass "the generated crontab's ownership line names the application (melody-example)"
else
    check_fail "the generated crontab's ownership line does not name the application"
fi

# two applications sharing one output directory: a NEIGHBOUR is a second binary of the example, built into its
# own directory and declaring another cli name in its .env.local (the process environment is ignored by
# design; the same shape as the teardown-budget section). It writes its crontab beside the example's, a
# LEGACY file written before the line named the application is planted with the bare marker, and then the
# example sweeps: its own stale destination is emptied, the neighbour's and the legacy file are left byte
# for byte — the very files the bare, application-blind marker used to empty on every deploy. Both
# survivors are read back from the directory afterwards, not from the sweep's report of itself.
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "WORK_DIRECTORY=/tmp/example-neighbour-e2e
    rm -rf \"\${WORK_DIRECTORY}\"
    mkdir -p \"\${WORK_DIRECTORY}\"
    if ! go build -o \"\${WORK_DIRECTORY}/example-neighbour\" . >/tmp/example-neighbour-build.log 2>&1; then
        echo build_failed=1
        cat /tmp/example-neighbour-build.log
        exit 0
    fi
    cp .env \"\${WORK_DIRECTORY}/.env\"
    cp -r public \"\${WORK_DIRECTORY}/public\"
    printf 'MELODY_CLI_NAME=melody-example-neighbour\n' > \"\${WORK_DIRECTORY}/.env.local\"
    rm -rf /tmp/cron-prune-band && mkdir -p /tmp/cron-prune-band
    (cd \"\${WORK_DIRECTORY}\" && ./example-neighbour melody:cron:generate --out /tmp/cron-prune-band/neighbour.crontab >/dev/null 2>&1; echo neighbour_status=\$?)
    printf '#\n# GENERATED FILE\n# DO NOT EDIT LOCALLY\n#\n# owned by melody:cron:generate\n#\n*/5 * * * * root /usr/local/bin/legacy-job\n' > /tmp/cron-prune-band/legacy.crontab
    go run . melody:cron:generate --out /tmp/cron-prune-band/stale.crontab >/dev/null 2>&1
    NEIGHBOUR_BEFORE=\$(md5sum < /tmp/cron-prune-band/neighbour.crontab)
    LEGACY_BEFORE=\$(md5sum < /tmp/cron-prune-band/legacy.crontab)
    go run . melody:cron:generate --out /tmp/cron-prune-band/crontab --prune >/dev/null 2>&1
    echo prune_status=\$?
    NEIGHBOUR_AFTER=\$(md5sum < /tmp/cron-prune-band/neighbour.crontab 2>/dev/null)
    LEGACY_AFTER=\$(md5sum < /tmp/cron-prune-band/legacy.crontab 2>/dev/null)
    if grep -qxF '# owned by melody:cron:generate for melody-example-neighbour' /tmp/cron-prune-band/neighbour.crontab && grep -q 'product:list' /tmp/cron-prune-band/neighbour.crontab; then echo neighbour_named_and_live=1; else echo neighbour_named_and_live=0; fi
    if [ \"\${NEIGHBOUR_BEFORE}\" = \"\${NEIGHBOUR_AFTER}\" ]; then echo neighbour_intact=1; else echo neighbour_intact=0; fi
    if [ \"\${LEGACY_BEFORE}\" = \"\${LEGACY_AFTER}\" ] && grep -qxF '# owned by melody:cron:generate' /tmp/cron-prune-band/legacy.crontab; then echo legacy_intact=1; else echo legacy_intact=0; fi
    if grep -qxF '# owned by melody:cron:generate for melody-example' /tmp/cron-prune-band/stale.crontab && ! grep -q 'product:list' /tmp/cron-prune-band/stale.crontab; then echo own_stale_emptied=1; else echo own_stale_emptied=0; fi"
NEIGHBOUR_SWEEP_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

if grep -qx 'neighbour_named_and_live=1' <<<"${NEIGHBOUR_SWEEP_STRING}" && grep -qx 'prune_status=0' <<<"${NEIGHBOUR_SWEEP_STRING}"; then
    check_pass "a second application built from the example writes its own ownership line (melody-example-neighbour) beside the example's"
else
    check_fail "the neighbour application did not write a crontab under its own ownership line: ${NEIGHBOUR_SWEEP_STRING}"
fi

if grep -qx 'neighbour_intact=1' <<<"${NEIGHBOUR_SWEEP_STRING}"; then
    check_pass "--prune left the neighbour application's crontab byte for byte"
else
    check_fail "--prune touched the neighbour application's crontab: ${NEIGHBOUR_SWEEP_STRING}"
fi

if grep -qx 'legacy_intact=1' <<<"${NEIGHBOUR_SWEEP_STRING}"; then
    check_pass "--prune left a crontab written before the line named the application byte for byte, bare marker still on it"
else
    check_fail "--prune touched a crontab carrying the bare marker: ${NEIGHBOUR_SWEEP_STRING}"
fi

if grep -qx 'own_stale_emptied=1' <<<"${NEIGHBOUR_SWEEP_STRING}"; then
    check_pass "--prune still emptied the example's own stale destination down to its named header"
else
    check_fail "--prune no longer sweeps the example's own stale destination: ${NEIGHBOUR_SWEEP_STRING}"
fi

# the k8s manifests open with the same marker as a leading YAML comment, which is what makes a k8s output
# directory reconcilable by the same sweep
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "rm -f /tmp/cron-band-k8s.yaml; go run . melody:cron:generate --template k8s --image registry.example/app:1 --out /tmp/cron-band-k8s.yaml >/dev/null 2>&1; cat /tmp/cron-band-k8s.yaml 2>/dev/null"
K8S_MANIFEST_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

if grep -qxF '# owned by melody:cron:generate for melody-example' <<<"${K8S_MANIFEST_STRING}" && grep -q 'apiVersion: batch/v1' <<<"${K8S_MANIFEST_STRING}"; then
    check_pass "the k8s manifests carry the application's ownership line beside their CronJob documents"
else
    check_fail "the k8s manifests do not carry the application's ownership line (or rendered no CronJob)"
fi

check_section_end "V4 CRON CRONTAB-NO-USER TEMPLATE" "${TAG_VALIDATE}" "e2e"


# ---------------------------------------------------------------------------------------------------
# V4 CRON GENERATE — the destination, the binary and the heartbeat a bare generate resolves on its own
# ---------------------------------------------------------------------------------------------------

check_section_start "V4 CRON GENERATE" "${TAG_VALIDATE}" "e2e"

# a built binary in a directory of its own, beside a copy of the example's .env, so the project directory is the
# workspace: a generate with no --out writes where the destination parameter points under it, every entry names the
# binary that ran the generate, since neither --binary nor its parameter is set, and the heartbeat the example's
# environment opts into is one more entry touching a file under the logs directory. The k8s arm refuses a namespace
# that is not an RFC 1123 label before any manifest is written, naming it
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "WORK_DIRECTORY=/tmp/example-cron-generate-e2e
    rm -rf \"\${WORK_DIRECTORY}\"
    mkdir -p \"\${WORK_DIRECTORY}\"
    if ! go build -o \"\${WORK_DIRECTORY}/example-cron\" . >/tmp/example-cron-build.log 2>&1; then
        echo build_failed=1
        exit 0
    fi
    cp .env \"\${WORK_DIRECTORY}/.env\"
    cp -r public \"\${WORK_DIRECTORY}/public\"
    cd \"\${WORK_DIRECTORY}\" || exit 1
    ./example-cron melody:cron:generate >/tmp/example-cron-generate.log 2>&1
    echo \"generate_exit=\$?\"
    if [ -s generated_conf/cron/crontab ]; then echo destination_written=1; else echo destination_written=0; fi
    grep -v '^#' generated_conf/cron/crontab 2>/dev/null | grep -c \"^[^ ]* [^ ]* [^ ]* [^ ]* [^ ]* [^ ]* \${WORK_DIRECTORY}/example-cron \" | sed 's/^/entries_on_the_binary=/'
    grep -v '^#' generated_conf/cron/crontab 2>/dev/null | grep -v \"\${WORK_DIRECTORY}/example-cron \" | grep -v '/heartbeat.crontab\$' | grep -c '[a-z]' | sed 's/^/entries_elsewhere=/'
    grep -c \"^\* \* \* \* \* [^ ]* /bin/touch \${WORK_DIRECTORY}/var/log/cron/heartbeat.crontab\$\" generated_conf/cron/crontab 2>/dev/null | sed 's/^/heartbeat_entries=/'
    ./example-cron melody:cron:generate --template k8s --image example:e2e --namespace Bad_NS --out \"\${WORK_DIRECTORY}/k8s.yaml\" >/tmp/example-cron-generate.log 2>&1
    echo \"k8s_bad_namespace_exit=\$?\"
    if grep -q 'k8s namespace \"Bad_NS\" is not a valid RFC 1123 label' /tmp/example-cron-generate.log; then echo k8s_bad_namespace_named=1; else echo k8s_bad_namespace_named=0; fi
    if [ -e \"\${WORK_DIRECTORY}/k8s.yaml\" ]; then echo k8s_manifest_written=1; else echo k8s_manifest_written=0; fi
    cd / && rm -rf \"\${WORK_DIRECTORY}\" /tmp/example-cron-build.log /tmp/example-cron-generate.log"
V4_CRON_GENERATE_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
printf '%s\n' "${V4_CRON_GENERATE_OUTPUT_STRING}"

cron_generate_has() {
    grep -qx "${1}" <<<"${V4_CRON_GENERATE_OUTPUT_STRING}"
}

cron_generate_value() {
    printf '%s' "${V4_CRON_GENERATE_OUTPUT_STRING}" | grep -o "^${1}=.*" | head -1 || true
}

if cron_generate_has 'generate_exit=0' && cron_generate_has 'destination_written=1'; then
    check_pass "melody:cron:generate with no --out writes generated_conf/cron/crontab, where the destination parameter points"
else
    check_fail "the bare generate did not write the parameter's destination ($(cron_generate_value generate_exit) $(cron_generate_value destination_written))"
fi

if [[ 0 -lt "$(cron_generate_value entries_on_the_binary | cut -d= -f2)" ]] && cron_generate_has 'entries_elsewhere=0'; then
    check_pass "every generated command entry runs the binary that ran the generate ($(cron_generate_value entries_on_the_binary | cut -d= -f2) entries), none some other path"
else
    check_fail "the entries do not name the running binary ($(cron_generate_value entries_on_the_binary) $(cron_generate_value entries_elsewhere))"
fi

if cron_generate_has 'heartbeat_entries=1'; then
    check_pass "the heartbeat the environment opts into is one every-minute entry touching heartbeat.crontab under the logs directory"
else
    check_fail "the generated crontab carries no heartbeat entry under the logs directory ($(cron_generate_value heartbeat_entries))"
fi

if cron_generate_has 'k8s_bad_namespace_exit=1' && cron_generate_has 'k8s_bad_namespace_named=1' && cron_generate_has 'k8s_manifest_written=0'; then
    check_pass "the k8s template refuses the namespace Bad_NS as not an RFC 1123 label, naming it, and writes no manifest"
else
    check_fail "the k8s template did not refuse Bad_NS ($(cron_generate_value k8s_bad_namespace_exit) $(cron_generate_value k8s_bad_namespace_named) $(cron_generate_value k8s_manifest_written))"
fi

check_section_end "V4 CRON GENERATE" "${TAG_VALIDATE}" "e2e"


# ---------------------------------------------------------------------------------------------------
# CRON IN-PROCESS RUNNER — the same Configuration drives melody:cron:run, which ticks in-process
# ---------------------------------------------------------------------------------------------------

check_section_start "V4 CRON IN-PROCESS RUNNER" "${TAG_VALIDATE}" "e2e"

# a clean exit alone would also pass with a runner that never parsed the Configuration; the example schedules
# product:list with a system user, and the fourth major's runner refuses such an entry at construction unless
# RunnerConfig.EntryUserIgnored admits it, logging nothing when it does. So the user the crontab generated from the
# same Configuration names for product:list, beside a clean once-run, proves the runner resolved the shared entries
# and honoured the door. Whether an entry actually fires depends on the wall minute, so firing itself is asserted by
# the unit tests
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . melody:cron:run --once >/dev/null 2>&1; echo status=\$?; go run . melody:cron:generate --out /tmp/cron-runner-user.crontab >/dev/null 2>&1; grep -v '^#' /tmp/cron-runner-user.crontab 2>/dev/null | grep ' product:list ' | awk '{print \"product_list_user=\" \$6}' | head -1; rm -f /tmp/cron-runner-user.crontab"
RUNNER_ONCE_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

if grep -q 'status=0' <<<"${RUNNER_ONCE_STRING}"; then
    check_pass "melody:cron:run --once evaluated the schedule in-process and exited cleanly"
else
    check_fail "melody:cron:run --once did not exit cleanly (${RUNNER_ONCE_STRING:-<empty>})"
fi

V4_PRODUCT_LIST_USER_STRING="$(printf '%s' "${RUNNER_ONCE_STRING}" | grep -o '^product_list_user=.*' | head -1 | cut -d= -f2 || true)"

if grep -q 'status=0' <<<"${RUNNER_ONCE_STRING}" && [[ -n "${V4_PRODUCT_LIST_USER_STRING}" && "${V4_PRODUCT_LIST_USER_STRING}" != "/"* ]]; then
    check_pass "the runner admitted the shared Configuration's product:list entry, which names the system user ${V4_PRODUCT_LIST_USER_STRING}, through RunnerConfig.EntryUserIgnored"
else
    check_fail "the runner's admission of the user-carrying entry is not proved (product:list user ${V4_PRODUCT_LIST_USER_STRING:-<none>}; ${RUNNER_ONCE_STRING:-<empty>})"
fi

# the entry count in the envelope is deterministic whatever the wall minute: configured counts entries, not
# dispatches. v4 schedules FIVE commands with its catalogue database: the four of v3 (v1 and v2 schedule three, the
# exchange-rate refresh being the fourth) and the outbox relay every minute, so the number is asserted per major
# rather than shared, and it moves in the same edit that adds or removes an
# entry from the Configuration.
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . melody:cron:run --once --format=json 2>/dev/null"
RUNNER_JSON_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | tr -d ' \n\t')"

if grep -q '"configured":5' <<<"${RUNNER_JSON_STRING}"; then
    check_pass "the v4 runner's json envelope counts the five configured entries, the outbox relay among them"
else
    check_fail "the v4 runner's json envelope does not count the five configured entries: ${RUNNER_JSON_STRING:-<empty>}"
fi

# the information command is the worker's minute heartbeat, so the once-run dispatches it whatever the wall minute
# (on the hour and the half hour the rates and the reading join it): the envelope names its run under the schedule
# every minute matches, the journal holds the run's output record under the same run id, and the evaluated minute is
# stamped in Bucharest, the zone the configuration declares (+02:00 or +03:00 with daylight saving)
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . melody:cron:run --once --format=json 2>/dev/null | tail -1 >/tmp/cron-once.json
    tr -d ' \n\t' </tmp/cron-once.json | grep -o '\"at\":\"[^\"]*\"' | head -1 | sed 's/^/at=/'
    RUN_ID=\$(tr -d ' \n\t' </tmp/cron-once.json | grep -o '{\"command\":\"app:info\",\"schedule\":\"\*\*\*\*\*\",\"arguments\":\[\],\"runId\":\"[0-9a-f-]*\",\"durationMilliseconds\":[0-9]*,\"failed\":false' | grep -o '\"runId\":\"[0-9a-f-]*\"' | cut -d'\"' -f4)
    echo \"heartbeat_run=\${RUN_ID:-none}\"
    echo \"journaled=\$(grep '\"message\":\"cron: scheduled command output\"' var/log/dev.log | grep -c \"\${RUN_ID:-none}\")\"
    rm -f /tmp/cron-once.json"
V4_CRON_HEARTBEAT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
if grep -qE '^at="at":"[0-9T:-]+\+0[23]:00"$' <<<"${V4_CRON_HEARTBEAT_STRING}" \
    && grep -qE '^heartbeat_run=[0-9a-f]{8}-' <<<"${V4_CRON_HEARTBEAT_STRING}" \
    && grep -qx 'journaled=1' <<<"${V4_CRON_HEARTBEAT_STRING}"; then
    check_pass "the once-run dispatched the minute heartbeat app:info, journaled under its run id, on a minute stamped in Bucharest"
else
    check_fail "the minute heartbeat did not hold: ${V4_CRON_HEARTBEAT_STRING:-<empty>}"
fi

check_section_end "V4 CRON IN-PROCESS RUNNER" "${TAG_VALIDATE}" "e2e"


# ---------------------------------------------------------------------------------------------------
# COMMAND-OWNED ROLE FLAG — a command's own --role after the command name is not the runtime process role
# ---------------------------------------------------------------------------------------------------

check_section_start "V4 COMMAND-OWNED ROLE FLAG" "${TAG_VALIDATE}" "e2e"

# the value is one the command REFUSES, and the refusal quotes it back: that is what shows the flag reached
# this command rather than the runtime's process-role parser, and it leaves the directory untouched. The
# command grants for real now, so an assertion built on a successful grant would have to give the role back,
# and there is no door that revokes one.
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . example:grant:role --role 'ROLE_X,ADMIN' ada 2>&1 | sed 's/\x1b\[[0-9;]*m//g'"
GRANT_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

if grep -q 'role "ROLE_X,ADMIN" must not contain commas' <<<"${GRANT_OUTPUT_STRING}"; then
    check_pass "a command's own --role after the command name reaches the command (not the runtime role parser)"
else
    check_fail "the command-owned --role flag did not reach the command (${GRANT_OUTPUT_STRING:-<empty>})"
fi

# a spelling outside the application's vocabulary is refused by name, before the directory is read: the
# voter compares a role's spelling exactly, so a misspelt role used to be stored, announced as granted and
# grant nothing
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . example:grant:role --role ROLE_ADMIM ada 2>&1 | sed 's/\x1b\[[0-9;]*m//g'"
MISSPELT_GRANT_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

if grep -q 'role "ROLE_ADMIM" is not one this application knows (ROLE_USER, ROLE_EDITOR, ROLE_ADMIN)' <<<"${MISSPELT_GRANT_OUTPUT_STRING}"; then
    check_pass "a role outside the application's vocabulary is refused by name, with the vocabulary"
else
    check_fail "a misspelt role was not refused (${MISSPELT_GRANT_OUTPUT_STRING:-<empty>})"
fi

check_section_end "V4 COMMAND-OWNED ROLE FLAG" "${TAG_VALIDATE}" "e2e"


# ---------------------------------------------------------------------------------------------------
# LAZY SERVICE RESOLUTION — the container.Lazy handle resolves the user service at first run, not at boot
# ---------------------------------------------------------------------------------------------------

check_section_start "V4 LAZY SERVICE RESOLUTION" "${TAG_VALIDATE}" "e2e"

# the handle resolves the user service inside the command body: the lookup that refuses the unknown account is
# the one the lazily resolved service performs, at the first run and not at boot
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . example:grant:role --role ROLE_ADMIN ada 2>&1 | sed 's/\x1b\[[0-9;]*m//g'"
LAZY_GRANT_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

if grep -q 'user "ada" does not exist' <<<"${LAZY_GRANT_OUTPUT_STRING}"; then
    check_pass "the lazily resolved user service refused the unknown account inside the command body"
else
    check_fail "the lazily resolved user service did not refuse the unknown account (${LAZY_GRANT_OUTPUT_STRING:-<empty>})"
fi

check_section_end "V4 LAZY SERVICE RESOLUTION" "${TAG_VALIDATE}" "e2e"


# ---------------------------------------------------------------------------------------------------
# a session on the dev-supervised example for the sections whose routes carry a role (the fourth major signs in at
# /login/check/, checks the session's csrf token on every write riding it and signs out by POST) — the product delete
# and the message bus doors write into a backend, so they sit behind ROLE_EDITOR like the catalogue writes. The
# http client the dev image ships is busybox wget, which has no cookie jar: the sign-in captures the
# Set-Cookie header the login door answers (-S prints the server headers on stderr) and every call of the
# section presents it back through --header. The snippets are container-side bash, spliced verbatim into
# the run_in_dev_capture scripts below, hence the quoted here-documents: nothing in them expands here.
# ---------------------------------------------------------------------------------------------------

read -r -d '' EXAMPLE_SIGN_IN_SNIPPET <<'SNIPPET' || true
    SESSION_COOKIE_VALUE=$(wget -q -S -O /dev/null --header='Content-Type: application/json' --post-data='{"username":"editor","password":"editor"}' --header='Accept: application/json' "${EXAMPLE_V4_BASE_URL}/login/check/" 2>&1 | sed -n 's/^ *Set-Cookie: *\([^;]*\).*/\1/p' | head -1)
    if [ -z "${SESSION_COOKIE_VALUE}" ]; then
        echo example_session=0
    else
        echo example_session=1
    fi
    SESSION_COOKIE_HEADER="Cookie: ${SESSION_COOKIE_VALUE}"
    CSRF_TOKEN=$(wget -q -O- --header="${SESSION_COOKIE_HEADER}" --header='Accept: application/json' "${EXAMPLE_V4_BASE_URL}/csrf/token/" 2>/dev/null | grep -o '"token":"[^"]*"' | cut -d'"' -f4)
    CSRF_HEADER="X-CSRF-Token: ${CSRF_TOKEN}"
SNIPPET

read -r -d '' EXAMPLE_SIGN_OUT_SNIPPET <<'SNIPPET' || true
    wget -q -O /dev/null --post-data='' --header="${SESSION_COOKIE_HEADER}" --header="${CSRF_HEADER}" "${EXAMPLE_V4_BASE_URL}/logout/" 2>/dev/null || true
SNIPPET

# raw_status writes a hand-built request (printf format, then its arguments) to host:port and answers the status code
# of the reply. busybox wget has no method flag and busybox nc closes the connection when its stdin ends, so the
# request goes through bash's /dev/tcp: the connection stays open until the status line is read, for up to five
# seconds, rather than for a fixed delay a slow backend could outrun
read -r -d '' RAW_STATUS_SNIPPET <<'SNIPPET' || true
    raw_status() {
        RAW_STATUS_HOST_PORT="$1"
        shift
        RAW_STATUS_LINE=""
        if exec 3<>"/dev/tcp/${RAW_STATUS_HOST_PORT%:*}/${RAW_STATUS_HOST_PORT#*:}"; then
            printf "$@" >&3
            IFS= read -r -t 5 RAW_STATUS_LINE <&3 || true
            exec 3<&- 3>&-
        fi
        printf '%s\n' "${RAW_STATUS_LINE}" | tr -d '\r' | sed -n '1s/^HTTP\/[0-9.]* \([0-9]*\).*/\1/p'
    }
SNIPPET

# delete_probe_product creates a product of the seeded category and currency under the id it is handed, then deletes
# it through the api door, whose unit of work writes the product's outbox notice; busybox wget has no method flag, so
# the delete goes through raw_status
read -r -d '' PRODUCT_DELETE_SNIPPET <<'SNIPPET' || true
    delete_probe_product() {
        PROBE_HOST_PORT="${EXAMPLE_V4_BASE_URL#http://}"
        PROBE_CREATED=$(wget -q -O- --header="${SESSION_COOKIE_HEADER}" --header="${CSRF_HEADER}" --header='Content-Type: application/json' --header='Accept: application/json' --post-data="{\"id\":\"$1\",\"name\":\"Outbox probe\",\"description\":\"stack e2e\",\"categoryId\":\"cat-1\",\"price\":1,\"currencyId\":\"cur-eur\",\"stock\":1}" "${EXAMPLE_V4_BASE_URL}/products/api/create/" 2>/dev/null || true)
        case "${PROBE_CREATED}" in
            *'"success":true'*) echo product_created=1 ;;
            *) echo product_created=0 ;;
        esac
        echo "product_deleted=$(raw_status "${PROBE_HOST_PORT}" 'DELETE /products/api/delete/%s/ HTTP/1.1\r\nHost: %s\r\n%s\r\n%s\r\nAccept: application/json\r\nConnection: close\r\n\r\n' "$1" "${PROBE_HOST_PORT}" "${SESSION_COOKIE_HEADER}" "${CSRF_HEADER}")"
    }
SNIPPET

# ---------------------------------------------------------------------------------------------------
# OUTBOX FACTORIES END-TO-END — a product delete on the supervised app writes its notice, a separate cli process
# relays it
# ---------------------------------------------------------------------------------------------------

check_section_start "V4 OUTBOX FACTORIES END-TO-END" "${TAG_VALIDATE}" "e2e"

# the http half runs against the example the dev container already supervises on EXAMPLE_V4_BASE_URL (the
# same loopback address run.sh uses); wget is the http client the dev image ships (no curl). The relay
# half is a separate cli process, so store and relay factories are exercised across process boundaries.
# The sent count is read before and after: /outbox/status going green on rows sent by EARLIER runs would
# be a vacuous pass, so the assertion is that the count GREW, not that it exists
# the relay publishes onto the broker's outbox_notice queue, which nothing in the development stack consumes, so the
# queue is emptied out of band before the run: every message it holds afterwards is this run's, and the broker is not
# left one message fuller by every run
# a broker that answers without the queue holds no message there: on a fresh broker the relay declares it on its first
# publish, so the depth before is 0, not unknown; a broker that does not answer leaves the depth empty
outbox_queue_depth() {
    local QUEUE_LIST_STRING
    QUEUE_LIST_STRING="$(docker_compose_no_log exec -T rabbitmq rabbitmqctl list_queues -q name messages </dev/null 2>/dev/null)" || return 0

    printf '%s\n' "${QUEUE_LIST_STRING}" | awk '"outbox_notice" == $1 { found = 1; print $2 } END { if (1 != found) print 0 }'
}
docker_compose_no_log exec -T rabbitmq rabbitmqctl purge_queue -q outbox_notice </dev/null >/dev/null 2>&1 || true
OUTBOX_QUEUE_BEFORE_STRING="$(outbox_queue_depth)"

# each relay below takes the OLDEST pending row, so a row an earlier run left pending would be the one published and
# this run's would read as unsent; a leftover is a finding of its own, named, never purged in silence. The deleted
# product's id is this run's and is the notice's reference, so the message read back is told from any other run's by it
OUTBOX_PENDING_BEFORE_STRING="$(e2e_mysql_scalar "melody_example_v4" "SELECT CONCAT(COUNT(*), ':', COALESCE(GROUP_CONCAT(id ORDER BY id), '')) FROM melody_outbox WHERE status = 'pending' AND type_name = 'outbox_notice'")"
if [[ "0:" == "${OUTBOX_PENDING_BEFORE_STRING}" ]]; then
    check_pass "the outbox holds no pending row before the section runs, so each relay below takes this run's row"
else
    check_fail "the outbox holds pending rows an earlier run left (count:ids ${OUTBOX_PENDING_BEFORE_STRING:-<no answer>}); the relays below would publish them instead of this run's"
fi

# every account an earlier section created left its welcome notice pending, since the development stack runs the
# http process alone, no cron worker relaying; a relay batch takes the oldest rows, so that backlog is published first, onto its own welcome_email queue, until
# none is left or a pass publishes none
flush_welcome_backlog() {
    local PENDING_STRING
    local PREVIOUS_STRING=""
    for _ in $(seq 1 10); do
        PENDING_STRING="$(e2e_mysql_scalar "melody_example_v4" "SELECT COUNT(*) FROM melody_outbox WHERE status = 'pending' AND type_name = 'welcome_email'")"
        if [[ "0" == "${PENDING_STRING}" ]] || [[ "${PREVIOUS_STRING}" == "${PENDING_STRING}" ]]; then
            return 0
        fi
        PREVIOUS_STRING="${PENDING_STRING}"
        run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . melody:outbox:relay --limit 1 >/dev/null 2>&1"
    done
}
flush_welcome_backlog

OUTBOX_RELAY_REFERENCE_STRING="stack-e2e-relay-$(date +%s)"

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "${RAW_STATUS_SNIPPET}
${PRODUCT_DELETE_SNIPPET}
    ANONYMOUS_STATUS=\$(wget -q -S -O /dev/null \"\${EXAMPLE_V4_BASE_URL}/outbox/status\" 2>&1 | sed -n 's/^ *HTTP\/[0-9.]* \([0-9]*\).*/\1/p' | head -1)
    echo \"anonymous_status=\${ANONYMOUS_STATUS:-none}\"
${EXAMPLE_SIGN_IN_SNIPPET}
    STATUS_BODY=\$(wget -q -O- --header=\"\${SESSION_COOKIE_HEADER}\" \"\${EXAMPLE_V4_BASE_URL}/outbox/status\" 2>/dev/null || true)
    case \"\${STATUS_BODY}\" in
        *'\"success\":true'*) echo outbox_reachable=1 ;;
        *) echo outbox_reachable=0 ;;
    esac
    BEFORE_SENT=\$(printf '%s' \"\${STATUS_BODY}\" | grep -o '\"sent\":[0-9]*' | head -1 | cut -d: -f2)
    echo \"before_sent=\${BEFORE_SENT:-0}\"
    delete_probe_product '${OUTBOX_RELAY_REFERENCE_STRING}'
    # the outbox available_at has second precision, so the relay claims the row only once it is a full second old
    sleep 2
    go run . melody:outbox:relay --limit 1 >/tmp/outbox-relay.log 2>&1
    echo \"relay_status=\$?\"
    AFTER_BODY=\$(wget -q -O- --header=\"\${SESSION_COOKIE_HEADER}\" \"\${EXAMPLE_V4_BASE_URL}/outbox/status\" 2>/dev/null || true)
    printf '%s\n' \"\${AFTER_BODY}\"
    AFTER_SENT=\$(printf '%s' \"\${AFTER_BODY}\" | grep -o '\"sent\":[0-9]*' | head -1 | cut -d: -f2)
    echo \"after_sent=\${AFTER_SENT:-0}\"
${EXAMPLE_SIGN_OUT_SNIPPET}"
OUTBOX_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

printf '%s\n' "${OUTBOX_OUTPUT_STRING}"

# the supervised app is the other half of this check: when it is down (or serving a binary too old to have
# the outbox routes) nothing about the factories is exercised, so say that distinctly instead of letting
# the empty responses trip the assertions below. Reflex restarts the supervised app on any .go/.env change;
# `./dc restart dev` forces a resync when in doubt
if ! grep -q 'outbox_reachable=1' <<<"${OUTBOX_OUTPUT_STRING}"; then
    check_fail "the dev-supervised example on EXAMPLE_V4_BASE_URL is unreachable or lacks the outbox routes (stale supervised binary? reflex restarts it on .go/.env changes; ./dc restart dev forces a resync) — the outbox factories were not exercised"
    check_section_end "V4 OUTBOX FACTORIES END-TO-END" "${TAG_VALIDATE}" "e2e"
else

# the doors carry ROLE_EDITOR: the anonymous read is the arm that keeps them off the public rule table, and the
# session is what the rest of the section drives them through — without it every number below is a 401 body
if grep -q 'anonymous_status=401' <<<"${OUTBOX_OUTPUT_STRING}"; then
    check_pass "GET /outbox/status refuses an anonymous client with 401"
else
    check_fail "GET /outbox/status did not answer 401 to an anonymous client ($(printf '%s' "${OUTBOX_OUTPUT_STRING}" | grep -o 'anonymous_status=[a-z0-9]*' | head -1)) — the outbox doors are public"
fi

if grep -q 'example_session=1' <<<"${OUTBOX_OUTPUT_STRING}"; then
    check_pass "the seeded editor signed in on the supervised example and the section carries its session"
else
    check_fail "the seeded editor could not sign in on the supervised example — the outbox doors were driven without a session"
fi

OUTBOX_PRODUCT_LEFT_STRING="$(e2e_mysql_scalar "melody_example_v4" "SELECT COUNT(*) FROM melody_example_v4_product WHERE id = '${OUTBOX_RELAY_REFERENCE_STRING}'")"
OUTBOX_NOTICE_COUNT_STRING="$(e2e_mysql_scalar "melody_example_v4" "SELECT COUNT(*) FROM melody_outbox WHERE payload LIKE '%${OUTBOX_RELAY_REFERENCE_STRING}%'")"
if grep -qx 'product_created=1' <<<"${OUTBOX_OUTPUT_STRING}" && grep -qx 'product_deleted=200' <<<"${OUTBOX_OUTPUT_STRING}" \
    && [[ "0" == "${OUTBOX_PRODUCT_LEFT_STRING}" ]] && [[ "1" == "${OUTBOX_NOTICE_COUNT_STRING}" ]]; then
    check_pass "the product delete answered 200, removed the product and wrote exactly one outbox notice naming it (read out of band)"
else
    check_fail "the product delete did not leave exactly one notice: $(printf '%s' "${OUTBOX_OUTPUT_STRING}" | grep -o 'product_[a-z]*=[0-9]*' | tr '\n' ' '), product rows left ${OUTBOX_PRODUCT_LEFT_STRING:-?}, notices ${OUTBOX_NOTICE_COUNT_STRING:-?}"
fi

if grep -q 'relay_status=0' <<<"${OUTBOX_OUTPUT_STRING}"; then
    check_pass "melody:outbox:relay --limit 1 ran as a separate process and exited zero"
else
    check_fail "melody:outbox:relay --limit 1 did not exit zero"
fi

OUTBOX_BEFORE_SENT_INTEGER="$(printf '%s' "${OUTBOX_OUTPUT_STRING}" | grep -o 'before_sent=[0-9]*' | head -1 | cut -d= -f2 || true)"
OUTBOX_AFTER_SENT_INTEGER="$(printf '%s' "${OUTBOX_OUTPUT_STRING}" | grep -o 'after_sent=[0-9]*' | head -1 | cut -d= -f2 || true)"

if grep -q '"sent":' <<<"${OUTBOX_OUTPUT_STRING}" \
    && [[ "${OUTBOX_AFTER_SENT_INTEGER:-0}" -gt "${OUTBOX_BEFORE_SENT_INTEGER:-0}" ]]; then
    check_pass "/outbox/status shows the sent count grew (${OUTBOX_BEFORE_SENT_INTEGER:-0} -> ${OUTBOX_AFTER_SENT_INTEGER:-0})"
else
    check_fail "the sent count did not grow (${OUTBOX_BEFORE_SENT_INTEGER:-0} -> ${OUTBOX_AFTER_SENT_INTEGER:-0}) — the relay published nothing"
fi

# the message the relay handed the broker, read out of band: the queue holds exactly the one this run published, its
# message id is the outbox row's own — the key a consumer deduplicates redeliveries on — and the row is the one the
# store marked sent. It is taken with an acknowledgement, so the queue is left empty
OUTBOX_QUEUE_AFTER_STRING="$(outbox_queue_depth)"
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "AUTHORIZATION=\"Authorization: Basic \$(printf 'guest:guest' | base64)\"
    wget -q -O - --header=\"\${AUTHORIZATION}\" --header='Content-Type: application/json' --post-data='{\"count\":1,\"ackmode\":\"ack_requeue_false\",\"encoding\":\"auto\"}' 'http://rabbitmq:15672/api/queues/%2F/outbox_notice/get' 2>/dev/null"
OUTBOX_MESSAGE_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
OUTBOX_MESSAGE_ID_STRING="$(printf '%s' "${OUTBOX_MESSAGE_STRING}" | grep -o '"message_id":"melody-outbox-[0-9]*"' | head -1 | grep -o '[0-9]*"$' | tr -d '"' || true)"
OUTBOX_ROW_STATUS_STRING="$(e2e_mysql_scalar "melody_example_v4" "SELECT status FROM melody_outbox WHERE id = '${OUTBOX_MESSAGE_ID_STRING:-0}'")"
OUTBOX_REFERENCE_ROW_ID_STRING="$(e2e_mysql_scalar "melody_example_v4" "SELECT id FROM melody_outbox WHERE payload LIKE '%${OUTBOX_RELAY_REFERENCE_STRING}%' ORDER BY id DESC LIMIT 1")"
OUTBOX_QUEUE_LEFT_STRING="$(outbox_queue_depth)"
if [[ "0" == "${OUTBOX_QUEUE_BEFORE_STRING}" ]] && [[ "1" == "${OUTBOX_QUEUE_AFTER_STRING}" ]] && [[ -n "${OUTBOX_MESSAGE_ID_STRING}" ]] \
    && [[ "${OUTBOX_REFERENCE_ROW_ID_STRING}" == "${OUTBOX_MESSAGE_ID_STRING}" ]] \
    && [[ "sent" == "${OUTBOX_ROW_STATUS_STRING}" ]] && grep -q "${OUTBOX_RELAY_REFERENCE_STRING}" <<<"${OUTBOX_MESSAGE_STRING}" \
    && grep -q 'the product Outbox probe was deleted' <<<"${OUTBOX_MESSAGE_STRING}" && [[ "0" == "${OUTBOX_QUEUE_LEFT_STRING}" ]]; then
    check_pass "the relayed notice of the deleted product reached outbox_notice as the one message there, carrying melody-outbox-${OUTBOX_MESSAGE_ID_STRING}, the id of the row the store marked sent (read out of band)"
else
    check_fail "the relayed notice was not the one message on the broker under its row's id (queue ${OUTBOX_QUEUE_BEFORE_STRING:-?} -> ${OUTBOX_QUEUE_AFTER_STRING:-?} -> ${OUTBOX_QUEUE_LEFT_STRING:-?}, message id ${OUTBOX_MESSAGE_ID_STRING:-<none>}, this run's row ${OUTBOX_REFERENCE_ROW_ID_STRING:-<none>}, status ${OUTBOX_ROW_STATUS_STRING:-<none>})"
fi

# the relay drains under the application's shared locker, so a replica holding the lease keeps every other one idle:
# with the lease planted out of band in redis under the relay's lock name, a relay run publishes nothing and the row a
# fresh product delete wrote stays pending; with the lease removed, the next run publishes it. The broker queue is emptied
# afterwards, as the section found it
OUTBOX_LEASE_REFERENCE_STRING="stack-e2e-lease-$(date +%s)"
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "redis_command() {
        ARGUMENTS=\"*\$#\r\n\"
        for ARGUMENT in \"\$@\"; do
            ARGUMENTS=\"\${ARGUMENTS}\\\$\${#ARGUMENT}\r\n\${ARGUMENT}\r\n\"
        done
        printf \"\${ARGUMENTS}\" | nc -w 2 redis 6379 | tr -d '\r'
    }
${RAW_STATUS_SNIPPET}
${PRODUCT_DELETE_SNIPPET}
${EXAMPLE_SIGN_IN_SNIPPET}
    delete_probe_product '${OUTBOX_LEASE_REFERENCE_STRING}' >/dev/null
${EXAMPLE_SIGN_OUT_SNIPPET}
    sleep 2
    echo \"lease_planted=\$(redis_command SET melody-example-v4:lock:melody-example-v4:outbox:relay held-by-the-e2e-harness NX PX 30000)\"
    go run . melody:outbox:relay --limit 1 >/dev/null 2>&1
    echo \"held_relay_status=\$?\"
    echo held_run_done=1"
OUTBOX_LEASE_HELD_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
OUTBOX_LEASE_ROW_WHILE_HELD_STRING="$(e2e_mysql_scalar "melody_example_v4" "SELECT status FROM melody_outbox WHERE payload LIKE '%${OUTBOX_LEASE_REFERENCE_STRING}%' ORDER BY id DESC LIMIT 1")"
OUTBOX_QUEUE_WHILE_HELD_STRING="$(outbox_queue_depth)"
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "printf '*2\r\n\$3\r\nDEL\r\n\$53\r\nmelody-example-v4:lock:melody-example-v4:outbox:relay\r\n' | nc -w 2 redis 6379 | tr -d '\r' | sed 's/^/lease_removed=/'
    go run . melody:outbox:relay --limit 1 >/dev/null 2>&1
    echo \"free_relay_status=\$?\""
OUTBOX_LEASE_FREE_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
OUTBOX_LEASE_ROW_AFTER_STRING="$(e2e_mysql_scalar "melody_example_v4" "SELECT status FROM melody_outbox WHERE payload LIKE '%${OUTBOX_LEASE_REFERENCE_STRING}%' ORDER BY id DESC LIMIT 1")"
docker_compose_no_log exec -T rabbitmq rabbitmqctl purge_queue -q outbox_notice </dev/null >/dev/null 2>&1 || true
if grep -qx 'lease_planted=+OK' <<<"${OUTBOX_LEASE_HELD_STRING}" && grep -qx 'held_relay_status=0' <<<"${OUTBOX_LEASE_HELD_STRING}" \
    && [[ "pending" == "${OUTBOX_LEASE_ROW_WHILE_HELD_STRING}" ]] && [[ "0" == "${OUTBOX_QUEUE_WHILE_HELD_STRING}" ]] \
    && grep -qx 'lease_removed=:1' <<<"${OUTBOX_LEASE_FREE_STRING}" \
    && [[ "sent" == "${OUTBOX_LEASE_ROW_AFTER_STRING}" ]]; then
    check_pass "a relay run while another holder has the outbox lease publishes nothing (the row stays pending), and the next run after the lease is gone publishes it (read out of band)"
else
    check_fail "the outbox relay did not honour the shared lease: ${OUTBOX_LEASE_HELD_STRING:-<empty>} ${OUTBOX_LEASE_FREE_STRING:-<empty>}, row while held ${OUTBOX_LEASE_ROW_WHILE_HELD_STRING:-<none>}, queue while held ${OUTBOX_QUEUE_WHILE_HELD_STRING:-?}, after ${OUTBOX_LEASE_ROW_AFTER_STRING:-<none>}"
fi

check_section_end "V4 OUTBOX FACTORIES END-TO-END" "${TAG_VALIDATE}" "e2e"


fi

# ---------------------------------------------------------------------------------------------------
# WELCOME MAIL THROUGH THE OUTBOX — an account created through the admin door writes its welcome notice in its unit,
# the relay publishes it to the async transport, a separate consumer sends it, mailpit receives it
# ---------------------------------------------------------------------------------------------------

check_section_start "V4 WELCOME MAIL THROUGH THE OUTBOX" "${TAG_VALIDATE}" "e2e"

# The creation must not send the mail inline: the account and its notice commit together, the relay publishes the
# notice onto the welcome_email queue and only melody:messagebus:consume, a SEPARATE process, hands it to the mailer.
# So mailpit is read for the address after the creation (none), and again after the relay and the consumer (exactly
# one). The queue is drained first, so a message an earlier run left cannot stand in for this run's.
# Neither consumer is bounded with `timeout`: `timeout go run .` orphans the compiled binary, which keeps eating the
# queue; each runs in its own process group (`set -m`) and the whole group is signalled.
EXAMPLE_ADMIN_SIGN_IN_SNIPPET="${EXAMPLE_SIGN_IN_SNIPPET//'{"username":"editor","password":"editor"}'/'{"username":"admin","password":"admin"}'}"
WELCOME_RUN_STRING="$(date +%s)"
WELCOME_USERNAME_STRING="welcome-probe-${WELCOME_RUN_STRING}"
WELCOME_ADDRESS_STRING="${WELCOME_USERNAME_STRING}@example.test"
WELCOME_TYPED_ADDRESS_STRING="Welcome-Probe-${WELCOME_RUN_STRING}@Example.Test"
WELCOME_MAILPIT_SEARCH_STRING="${MAILPIT_API_URL%/}/api/v1/search?query=to%3A${WELCOME_USERNAME_STRING}%40example.test"

flush_welcome_backlog

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "STATUS_BODY=\$(wget -q -O- \"\${EXAMPLE_V4_BASE_URL}/health\" 2>/dev/null || true)
    case \"\${STATUS_BODY}\" in
        *'\"success\":true'*) echo welcome_reachable=1 ;;
        *) echo welcome_reachable=0; exit 0 ;;
    esac
    welcome_mail_count() {
        wget -q -O- '${WELCOME_MAILPIT_SEARCH_STRING}' 2>/dev/null | grep -o '\"Subject\":\"Welcome to the Melody shop\"' | wc -l | tr -d ' '
    }
    set -m
    go run . melody:messagebus:consume --transport async --limit 0 >/tmp/welcome-drain.log 2>&1 &
    DRAIN_PID=\$!
    set +m
    DRAIN_STARTED=0
    for _ in \$(seq 1 900); do
        if grep -q 'messagebus:consume\\] \\[started' /tmp/welcome-drain.log 2>/dev/null; then
            DRAIN_STARTED=1
            break
        fi
        sleep 0.2
    done
    if [ \"\${DRAIN_STARTED}\" -ne 1 ]; then
        echo 'drain_start_timeout=1'
        kill -TERM -- -\${DRAIN_PID} 2>/dev/null || true
        wait \${DRAIN_PID} 2>/dev/null || true
        exit 0
    fi
    sleep 3
    kill -TERM -- -\${DRAIN_PID} 2>/dev/null || true
    wait \${DRAIN_PID} 2>/dev/null || true
${EXAMPLE_ADMIN_SIGN_IN_SNIPPET}
    CREATED=\$(wget -q -O- --header=\"\${SESSION_COOKIE_HEADER}\" --header=\"\${CSRF_HEADER}\" --header='Content-Type: application/json' --header='Accept: application/json' --post-data='{\"username\":\"${WELCOME_USERNAME_STRING}\",\"email\":\"${WELCOME_TYPED_ADDRESS_STRING}\",\"password\":\"welcome-probe-password\",\"roles\":[\"ROLE_USER\"]}' \"\${EXAMPLE_V4_BASE_URL}/users/api/create/\" 2>/dev/null || true)
    case \"\${CREATED}\" in
        *'\"success\":true'*) echo account_created=1 ;;
        *) echo account_created=0; printf '%s\n' \"\${CREATED}\" ;;
    esac
    printf '%s' \"\${CREATED}\" | grep -o '\"email\":\"[^\"]*\"' | head -1 | sed 's/^/answered_/'
    CREATED_ID=\$(printf '%s' \"\${CREATED}\" | grep -o '\"id\":\"[^\"]*\"' | head -1 | cut -d'\"' -f4)
    echo \"created_id=\${CREATED_ID}\"
${EXAMPLE_SIGN_OUT_SNIPPET}
    # the outbox available_at has second precision, so the relay claims the row only once it is a full second old
    sleep 2
    echo \"mail_before_relay=\$(welcome_mail_count)\"
    go run . melody:outbox:relay --limit 1 >/tmp/welcome-relay.log 2>&1
    echo \"relay_status=\$?\"
    sleep 2
    echo \"mail_after_relay=\$(welcome_mail_count)\"
    set -m
    go run . melody:messagebus:consume --transport async --limit 0 >/tmp/welcome-consume.log 2>&1 &
    CONSUME_PID=\$!
    set +m
    for _ in \$(seq 1 900); do
        if [ \"\$(welcome_mail_count)\" -ge 1 ] 2>/dev/null; then
            break
        fi
        sleep 0.2
    done
    # a second copy, were the relay or the consumer to send one, has the time to land before the count
    sleep 3
    kill -TERM -- -\${CONSUME_PID} 2>/dev/null || true
    wait \${CONSUME_PID} 2>/dev/null || true
    echo \"mail_after_consume=\$(welcome_mail_count)\"
    grep 'welcome email handed to the mailer' var/log/dev.log 2>/dev/null | grep -F \"\\\"userId\\\":\\\"\${CREATED_ID:-none}\\\"\" | tail -1 | sed 's/^/welcome_record=/'"
WELCOME_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

printf '%s\n' "${WELCOME_OUTPUT_STRING}"

welcome_value() {
    printf '%s' "${WELCOME_OUTPUT_STRING}" | grep -o "^$1=[0-9]*" | head -1 | cut -d= -f2
}

if ! grep -q 'welcome_reachable=1' <<<"${WELCOME_OUTPUT_STRING}"; then
    check_fail "the dev-supervised example on EXAMPLE_V4_BASE_URL is unreachable (reflex restarts it on .go/.env changes; ./dc restart dev forces a resync) — no account was created and no mail was relayed, this is not a welcome mail failure"
elif grep -q 'drain_start_timeout=1' <<<"${WELCOME_OUTPUT_STRING}"; then
    check_fail "the draining consumer never printed its start marker within the wait budget (cold build cache still compiling?) — the queue was NOT drained, so nothing below would have been this run's own message"
else

if grep -qx 'account_created=1' <<<"${WELCOME_OUTPUT_STRING}" && grep -qF "answered_\"email\":\"${WELCOME_ADDRESS_STRING}\"" <<<"${WELCOME_OUTPUT_STRING}"; then
    check_pass "the admin door created ${WELCOME_USERNAME_STRING} and answered the address lower-cased (${WELCOME_TYPED_ADDRESS_STRING} -> ${WELCOME_ADDRESS_STRING})"
else
    check_fail "the admin door did not create ${WELCOME_USERNAME_STRING} answering its lower-cased address"
fi

WELCOME_STORED_ADDRESS_STRING="$(e2e_mysql_scalar "melody_example_v4" "SELECT email FROM melody_example_v4_user WHERE username = '${WELCOME_USERNAME_STRING}'")"
WELCOME_ID_STRING="$(printf '%s' "${WELCOME_OUTPUT_STRING}" | grep -o '^created_id=.*' | head -1 | cut -d= -f2 || true)"
WELCOME_NOTICE_STRING="$(e2e_mysql_scalar "melody_example_v4" "SELECT CONCAT(COUNT(*), ':', COALESCE(MAX(status), '')) FROM melody_outbox WHERE type_name = 'welcome_email' AND CONVERT(payload USING utf8mb4) = '{\"userId\":\"${WELCOME_ID_STRING:-none}\"}'")"
if [[ "${WELCOME_ADDRESS_STRING}" == "${WELCOME_STORED_ADDRESS_STRING}" ]] && [[ "1:sent" == "${WELCOME_NOTICE_STRING}" ]]; then
    check_pass "the account holds its address lower-cased and exactly one welcome notice naming its id alone, sent by the relay (read out of band)"
else
    check_fail "wanted the stored address ${WELCOME_ADDRESS_STRING} and one sent welcome notice, got ${WELCOME_STORED_ADDRESS_STRING:-<none>} and count:status ${WELCOME_NOTICE_STRING:-<no answer>}"
fi

if grep -qx 'relay_status=0' <<<"${WELCOME_OUTPUT_STRING}"; then
    check_pass "melody:outbox:relay --limit 1 ran as a separate process and exited zero"
else
    check_fail "melody:outbox:relay --limit 1 did not exit zero"
fi

# the assertion that carries the section: neither the creation nor the relay sends the mail, the consumer does
if [[ "0" == "$(welcome_value mail_before_relay)" ]] && [[ "0" == "$(welcome_value mail_after_relay)" ]]; then
    check_pass "mailpit held no welcome mail to ${WELCOME_ADDRESS_STRING} after the creation nor after the relay — the mail went through the async transport"
else
    check_fail "a welcome mail reached mailpit before the consumer ran (after the creation $(welcome_value mail_before_relay), after the relay $(welcome_value mail_after_relay))"
fi

if [[ "1" == "$(welcome_value mail_after_consume)" ]]; then
    check_pass "the separate consumer sent exactly one welcome mail to ${WELCOME_ADDRESS_STRING}, read in mailpit"
else
    check_fail "mailpit holds $(welcome_value mail_after_consume) welcome mails to ${WELCOME_ADDRESS_STRING}, wanted exactly one"
fi

# the record the consumer wrote, as the file journal writes every record: one json object per line whose message and
# level come first, a UTC stamp at full nanosecond width and the context carrying the id of the consumer's process
WELCOME_RECORD_STRING="$(printf '%s' "${WELCOME_OUTPUT_STRING}" | grep -o '^welcome_record=.*' | head -1 | cut -d= -f2- || true)"
if grep -qE '^\{"message":"welcome email handed to the mailer","level":"info","time":"[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}\.[0-9]{9}Z","context":\{.*"processId":"[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}"' <<<"${WELCOME_RECORD_STRING}"; then
    check_pass "the consumer's record is one json line: message, level, a full-width UTC stamp and the consumer's process id"
else
    check_fail "the consumer's record is not in the journal's json form (${WELCOME_RECORD_STRING:-<none>})"
fi

fi

# the probe account goes through the admin door, so its cache and its trail end as any deleted account's do
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "${RAW_STATUS_SNIPPET}
${EXAMPLE_ADMIN_SIGN_IN_SNIPPET}
    PROBE_HOST_PORT=\"\${EXAMPLE_V4_BASE_URL#http://}\"
    PROBE_ID=\$(wget -q -O- --header=\"\${SESSION_COOKIE_HEADER}\" --header='Accept: application/json' \"\${EXAMPLE_V4_BASE_URL}/users/api/read/\" 2>/dev/null | grep -o '{[^{}]*\"username\":\"${WELCOME_USERNAME_STRING}\"[^{}]*}' | grep -o '\"id\":\"[^\"]*\"' | cut -d'\"' -f4)
    if [ -n \"\${PROBE_ID}\" ]; then
        echo \"probe_deleted=\$(raw_status \"\${PROBE_HOST_PORT}\" 'DELETE /users/api/delete/%s/ HTTP/1.1\r\nHost: %s\r\n%s\r\n%s\r\nAccept: application/json\r\nConnection: close\r\n\r\n' \"\${PROBE_ID}\" \"\${PROBE_HOST_PORT}\" \"\${SESSION_COOKIE_HEADER}\" \"\${CSRF_HEADER}\")\"
    fi
${EXAMPLE_SIGN_OUT_SNIPPET}"
if [[ "0" == "$(e2e_mysql_scalar "melody_example_v4" "SELECT COUNT(*) FROM melody_example_v4_user WHERE username = '${WELCOME_USERNAME_STRING}'")" ]]; then
    check_pass "the probe account ${WELCOME_USERNAME_STRING} was deleted through the admin door"
else
    check_fail "the probe account ${WELCOME_USERNAME_STRING} is left in the directory (${RUN_IN_DEV_OUTPUT_STRING:-<no output>})"
fi

check_section_end "V4 WELCOME MAIL THROUGH THE OUTBOX" "${TAG_VALIDATE}" "e2e"

# ---------------------------------------------------------------------------------------------------
# ENCRYPT FACTORY COMMAND — the bulk command resolves its database through the module factory at first run
# ---------------------------------------------------------------------------------------------------

check_section_start "V4 ENCRYPT FACTORY COMMAND" "${TAG_VALIDATE}" "e2e"

# the fourth major binds each two-factor column's seal to the column, and a bound column refuses a value without the
# marker by default: a plaintext row planted out of band is the downgrade the binding closes, so the bulk run stops on
# it rather than sealing it. The row the run works over is therefore a real enrollment, sealed by the application:
# the seeded user signs in, enrolls and confirms with the code totp:code computes from the secret on its stdin. The
# section releases the enrollment at its end through example:twofactor:reset, so no later sign-in meets a factor
ENCRYPT_ARGUMENTS_STRING="--table melody_example_v4_two_factor --primary-key user_identifier --column secret --column recovery_codes"
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "COOKIE=\$(wget -q -S -O /dev/null --header='Content-Type: application/json' --header='Accept: application/json' --post-data='{\"username\":\"user\",\"password\":\"user\"}' \"\${EXAMPLE_V4_BASE_URL}/login/check/\" 2>&1 | sed -n 's/^ *Set-Cookie: *\([^;]*\).*/\1/p' | head -1)
    TOKEN=\$(wget -q -O- --header=\"Cookie: \${COOKIE}\" --header='Accept: application/json' \"\${EXAMPLE_V4_BASE_URL}/csrf/token/\" 2>/dev/null | grep -o '\"token\":\"[^\"]*\"' | cut -d'\"' -f4)
    SECRET=\$(wget -q -O- --post-data='{\"currentPassword\":\"user\"}' --header=\"Cookie: \${COOKIE}\" --header=\"X-CSRF-Token: \${TOKEN}\" --header='Content-Type: application/json' --header='Accept: application/json' \"\${EXAMPLE_V4_BASE_URL}/twofactor/enroll\" 2>/dev/null | grep -o '\"secret\":\"[^\"]*\"' | cut -d'\"' -f4)
    CODE=\$(printf '%s' \"\${SECRET}\" | go run . totp:code 2>/dev/null | grep -oE '[0-9]{6}' | tail -1)
    wget -q -O- --post-data='' --header=\"Cookie: \${COOKIE}\" --header=\"X-CSRF-Token: \${TOKEN}\" --header=\"X-2FA-Code: \${CODE}\" --header='Accept: application/json' \"\${EXAMPLE_V4_BASE_URL}/twofactor/enroll/confirm\" 2>/dev/null | grep -o '\"enrolled\":true' | sed 's/^/confirm_/'
    BEFORE_COUNT=\$(grep -c 'encrypt database migration finished' var/log/dev.log 2>/dev/null || true)
    go run . melody:encrypt:database ${ENCRYPT_ARGUMENTS_STRING} --mode encrypt >/tmp/encrypt-database.log 2>&1; echo status=\$?
    AFTER_COUNT=\$(grep -c 'encrypt database migration finished' var/log/dev.log 2>/dev/null || true)
    echo \"migration_finished_before=\${BEFORE_COUNT:-0}\"
    echo \"migration_finished_after=\${AFTER_COUNT:-0}\"
    grep 'encrypt database migration finished' var/log/dev.log 2>/dev/null | tail -1 | grep -o '\"rows\":[0-9]*' | sed 's/^/finished_/'
    rm -f /tmp/encrypt-database.log"
ENCRYPT_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
ENCRYPT_ENROLLED_USER_STRING="$(e2e_mysql_scalar "melody_example_v4" "SELECT id FROM melody_example_v4_user WHERE username = 'user'")"

if grep -qx 'confirm_"enrolled":true' <<<"${ENCRYPT_OUTPUT_STRING}" && grep -qx 'status=0' <<<"${ENCRYPT_OUTPUT_STRING}"; then
    check_pass "melody:encrypt:database resolved its database through the factory and exited zero over the enrollment the application sealed"
else
    check_fail "melody:encrypt:database did not exit zero over a confirmed enrollment (${ENCRYPT_OUTPUT_STRING:-<empty>})"
fi

ENCRYPT_MARKER_BEFORE_INTEGER="$(printf '%s' "${ENCRYPT_OUTPUT_STRING}" | grep -o 'migration_finished_before=[0-9]*' | head -1 | cut -d= -f2 || true)"
ENCRYPT_MARKER_AFTER_INTEGER="$(printf '%s' "${ENCRYPT_OUTPUT_STRING}" | grep -o 'migration_finished_after=[0-9]*' | head -1 | cut -d= -f2 || true)"

if [[ "${ENCRYPT_MARKER_AFTER_INTEGER:-0}" -gt "${ENCRYPT_MARKER_BEFORE_INTEGER:-0}" ]] && grep -qx 'finished_"rows":1' <<<"${ENCRYPT_OUTPUT_STRING}"; then
    check_pass "the bulk migration ran to completion over the factory-resolved database, its finish record counting the one enrollment (${ENCRYPT_MARKER_BEFORE_INTEGER:-0} -> ${ENCRYPT_MARKER_AFTER_INTEGER:-0})"
else
    check_fail "the migration-finished marker did not appear over the one enrollment (${ENCRYPT_MARKER_BEFORE_INTEGER:-0} -> ${ENCRYPT_MARKER_AFTER_INTEGER:-0}; ${ENCRYPT_OUTPUT_STRING:-<empty>})"
fi

# the key rotation: the example lists two keys and encrypts under example-2026, so --mode reencrypt --target-key
# example-2027 moves both columns of the enrollment onto the next key, read out of band as the key id the bound
# envelope carries after its marker. A target the example does not list is refused before a row is written, the
# journal naming the key id; both keys stay listed, so every row still decrypts
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . melody:encrypt:database ${ENCRYPT_ARGUMENTS_STRING} --mode reencrypt --target-key example-2027 >/tmp/encrypt-rotate.log 2>&1; echo rotate_status=\$?
    FAILED_BEFORE=\$(grep -c '\"message\":\"encrypt database migration failed\"' var/log/dev.log 2>/dev/null || true)
    go run . melody:encrypt:database ${ENCRYPT_ARGUMENTS_STRING} --mode reencrypt --target-key no-such-key >/tmp/encrypt-rotate.log 2>&1; echo unknown_status=\$?
    FAILED_AFTER=\$(grep -c '\"message\":\"encrypt database migration failed\"' var/log/dev.log 2>/dev/null || true)
    if [ \"\${FAILED_AFTER:-0}\" -eq \$((\${FAILED_BEFORE:-0} + 1)) ] && grep '\"message\":\"encrypt database migration failed\"' var/log/dev.log | tail -1 | grep -q '\"keyId\":\"no-such-key\".*\"processedRows\":0'; then echo unknown_named=1; else echo \"unknown_named=0 (failure lines \${FAILED_BEFORE:-0} -> \${FAILED_AFTER:-0})\"; fi
    rm -f /tmp/encrypt-rotate.log"
ENCRYPT_ROTATION_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
ENCRYPT_ROTATED_KEYS_STRING="$(e2e_mysql_scalar "melody_example_v4" "SELECT CONCAT(SUBSTRING_INDEX(SUBSTRING(secret, 12), ':', 1), '/', SUBSTRING_INDEX(SUBSTRING(recovery_codes, 12), ':', 1)) FROM melody_example_v4_two_factor WHERE user_identifier = '${ENCRYPT_ENROLLED_USER_STRING:-none}'")"
if grep -qx 'rotate_status=0' <<<"${ENCRYPT_ROTATION_STRING}" && [[ "example-2027/example-2027" == "${ENCRYPT_ROTATED_KEYS_STRING}" ]] \
    && grep -qx 'unknown_status=1' <<<"${ENCRYPT_ROTATION_STRING}" && grep -qx 'unknown_named=1' <<<"${ENCRYPT_ROTATION_STRING}"; then
    check_pass "--mode reencrypt --target-key example-2027 moved both columns of the enrollment onto the next key (read out of band), and an unlisted key is refused before a row is written"
else
    check_fail "the key rotation did not hold: ${ENCRYPT_ROTATION_STRING:-<empty>}, enrollment keys ${ENCRYPT_ROTATED_KEYS_STRING:-<no row>}"
fi

# the downgrade the binding closes: a row planted out of band in plaintext, for an account with no enrollment of its
# own, stops the bulk run at that row, the journal's exit record naming the column, the row and the unbound value, and the row is
# left as it was planted; it is deleted after, and the enrollment above is released
ENCRYPT_PLANT_USER_STRING="$(e2e_mysql_scalar "melody_example_v4" "SELECT id FROM melody_example_v4_user WHERE id NOT IN (SELECT user_identifier FROM melody_example_v4_two_factor) ORDER BY id LIMIT 1")"
e2e_mysql_scalar "melody_example_v4" "INSERT INTO melody_example_v4_two_factor (user_identifier, secret, recovery_codes, created_at) VALUES ('${ENCRYPT_PLANT_USER_STRING:-none}', 'PLAINTEXT-SECRET-E2E', 'plaintext-recovery-e2e', NOW())" >/dev/null
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . melody:encrypt:database ${ENCRYPT_ARGUMENTS_STRING} --mode encrypt >/dev/null 2>&1; echo plant_status=\$?
    grep '\"message\":\"process exiting after unrecovered error\"' var/log/dev.log | tail -1 >/tmp/encrypt-plant.log
    if grep -q '\"id\":\"${ENCRYPT_PLANT_USER_STRING:-none}\"' /tmp/encrypt-plant.log && grep -q 'stored value is not bound to this column, which refuses unbound values' /tmp/encrypt-plant.log && grep -q '\"sealBinding\":\"melody_example_v4_two_factor.secret\"' /tmp/encrypt-plant.log; then echo plant_named=1; else echo plant_named=0; fi
    rm -f /tmp/encrypt-plant.log"
ENCRYPT_PLANT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
ENCRYPT_PLANTED_STATE_STRING="$(e2e_mysql_scalar "melody_example_v4" "SELECT CONCAT(secret = 'PLAINTEXT-SECRET-E2E', recovery_codes = 'plaintext-recovery-e2e') FROM melody_example_v4_two_factor WHERE user_identifier = '${ENCRYPT_PLANT_USER_STRING:-none}'")"
e2e_mysql_scalar "melody_example_v4" "DELETE FROM melody_example_v4_two_factor WHERE user_identifier = '${ENCRYPT_PLANT_USER_STRING:-none}'" >/dev/null
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . example:twofactor:reset user >/dev/null 2>&1; echo release_status=\$?"
ENCRYPT_RELEASE_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

if [[ -n "${ENCRYPT_PLANT_USER_STRING}" ]] && grep -qx 'plant_status=1' <<<"${ENCRYPT_PLANT_STRING}" && grep -qx 'plant_named=1' <<<"${ENCRYPT_PLANT_STRING}" \
    && [[ "11" == "${ENCRYPT_PLANTED_STATE_STRING}" ]] && grep -qx 'release_status=0' <<<"${ENCRYPT_RELEASE_STRING}"; then
    check_pass "a plaintext row planted out of band stops the bulk run at that row, refused as unbound to its column and left as planted, where the third major sealed it"
else
    check_fail "the planted plaintext row was not refused (user ${ENCRYPT_PLANT_USER_STRING:-<none>}, ${ENCRYPT_PLANT_STRING:-<empty>}, still plain: ${ENCRYPT_PLANTED_STATE_STRING:-<no row>}, ${ENCRYPT_RELEASE_STRING:-<no release>})"
fi

check_section_end "V4 ENCRYPT FACTORY COMMAND" "${TAG_VALIDATE}" "e2e"


# ---------------------------------------------------------------------------------------------------
# CRON RUNNER FLAG DEFAULT — an unset flag reads back its declared default; an explicit value still wins
# ---------------------------------------------------------------------------------------------------

check_section_start "V4 CRON RUNNER FLAG DEFAULT" "${TAG_VALIDATE}" "e2e"

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . product:list 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
PRODUCT_DEFAULT_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

if grep -q 'product list: limit=5' <<<"${PRODUCT_DEFAULT_OUTPUT_STRING}"; then
    check_pass "product:list without --limit reads back the declared default (limit=5)"
else
    check_fail "product:list without --limit did not honor the declared default of 5"
fi

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . product:list --limit 2 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
PRODUCT_EXPLICIT_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

if grep -q 'product list: limit=2' <<<"${PRODUCT_EXPLICIT_OUTPUT_STRING}"; then
    check_pass "product:list --limit 2 overrides the declared default (limit=2)"
else
    check_fail "product:list --limit 2 did not override the declared default"
fi

check_section_end "V4 CRON RUNNER FLAG DEFAULT" "${TAG_VALIDATE}" "e2e"


# ---------------------------------------------------------------------------------------------------
# WIRING GENERATE — the generator runs in the real application and reproduces the committed file
# ---------------------------------------------------------------------------------------------------

check_section_start "V4 WIRING GENERATE" "${TAG_VALIDATE}" "e2e"

# the unit test compares against the same project directory the application runs with, but only this
# invocation proves the command works from inside the app: a drift between the bind-set directories and
# the runtime project directory is exactly what the test alone once missed
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "rm -f /tmp/wiring_gen_check.go
    go run . melody:wiring:generate --strict --out /tmp/wiring_gen_check.go >/tmp/wiring-generate.log 2>&1
    echo \"wiring_exit_status=\$?\"
    if diff -q /tmp/wiring_gen_check.go generated/wiring_gen.go >/dev/null 2>&1; then
        echo 'wiring_identical=1'
    else
        echo 'wiring_identical=0'
        diff /tmp/wiring_gen_check.go generated/wiring_gen.go 2>&1 | head -20
    fi
    tail -3 /tmp/wiring-generate.log"
WIRING_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

WIRING_EXIT_STATUS_STRING="$(printf '%s' "${WIRING_OUTPUT_STRING}" | grep -o 'wiring_exit_status=[0-9]*' | head -1 | cut -d= -f2 || true)"

if [[ "${WIRING_EXIT_STATUS_STRING:-1}" -eq 0 ]]; then
    check_pass "melody:wiring:generate --strict exits zero from inside the application"
else
    check_fail "melody:wiring:generate --strict exited ${WIRING_EXIT_STATUS_STRING:-<none>} (${WIRING_OUTPUT_STRING})"
fi

if grep -q 'wiring_identical=1' <<<"${WIRING_OUTPUT_STRING}"; then
    check_pass "the regenerated wiring is identical to the generated/wiring_gen.go .dev/generate.sh wrote"
else
    check_fail "the regenerated wiring drifted from the file .dev/generate.sh wrote (${WIRING_OUTPUT_STRING})"
fi

# the documented stdout mode is a redirection into a Go file: the stream has to begin with the generated source, not
# with the report lines the command journals in that mode and not with the run banner — the first byte is the comment
# slash of the "Code generated" header
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . melody:wiring:generate 2>/dev/null | head -c 1 | od -An -c | tr -d ' '"
if [[ "$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | tr -d '[:space:]')" == "/" ]]; then
    check_pass "melody:wiring:generate on stdout begins with the generated source, not with the report"
else
    check_fail "melody:wiring:generate on stdout does not begin with the generated source (first byte: ${RUN_IN_DEV_OUTPUT_STRING})"
fi

check_section_end "V4 WIRING GENERATE" "${TAG_VALIDATE}" "e2e"


# ---------------------------------------------------------------------------------------------------
# OPENAPI GENERATE — the generator runs in the real application and emits a well-formed document
# ---------------------------------------------------------------------------------------------------

check_section_start "V4 OPENAPI GENERATE" "${TAG_VALIDATE}" "e2e"

# the unit tests exercise the schema mirror on synthetic types; only this invocation proves the command
# builds a document from the application's real routes and request types
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "rm -f /tmp/openapi_check.json
    go run . melody:openapi:generate --out /tmp/openapi_check.json >/tmp/openapi-generate.log 2>&1
    echo \"openapi_exit_status=\$?\"
    echo \"openapi_operation_count=\$(grep -c '\"operationId\"' /tmp/openapi_check.json 2>/dev/null || echo 0)\"
    echo \"openapi_schema_marker=\$(grep -c '\"schemas\"' /tmp/openapi_check.json 2>/dev/null || echo 0)\"
    tail -3 /tmp/openapi-generate.log"
OPENAPI_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

OPENAPI_EXIT_STATUS_STRING="$(printf '%s' "${OPENAPI_OUTPUT_STRING}" | grep -o 'openapi_exit_status=[0-9]*' | head -1 | cut -d= -f2 || true)"
OPENAPI_OPERATION_COUNT_STRING="$(printf '%s' "${OPENAPI_OUTPUT_STRING}" | grep -o 'openapi_operation_count=[0-9]*' | head -1 | cut -d= -f2 || true)"

if [[ "${OPENAPI_EXIT_STATUS_STRING:-1}" -eq 0 ]]; then
    check_pass "melody:openapi:generate exits zero from inside the application"
else
    check_fail "melody:openapi:generate exited ${OPENAPI_EXIT_STATUS_STRING:-<none>} (${OPENAPI_OUTPUT_STRING})"
fi

if [[ "${OPENAPI_OPERATION_COUNT_STRING:-0}" -gt 0 ]] && grep -q 'openapi_schema_marker=[1-9]' <<<"${OPENAPI_OUTPUT_STRING}"; then
    check_pass "the generated document carries the application's operations and component schemas"
else
    check_fail "the generated document is missing operations or schemas (${OPENAPI_OUTPUT_STRING})"
fi

# the documented stdout mode is a redirection into a file a parser reads: the first byte of the stream has to be the
# document's, not the run banner's escape sequence — the command declares --quiet defaulting to true for exactly this
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . melody:openapi:generate 2>/dev/null | head -c 1 | od -An -c | tr -d ' '"
if [[ "$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | tr -d '[:space:]')" == "{" ]]; then
    check_pass "melody:openapi:generate on stdout begins with the document, not with the run banner"
else
    check_fail "melody:openapi:generate on stdout does not begin with the document (first byte: ${RUN_IN_DEV_OUTPUT_STRING})"
fi

check_section_end "V4 OPENAPI GENERATE" "${TAG_VALIDATE}" "e2e"


# ---------------------------------------------------------------------------------------------------
# OPTIONAL ENV KEY — the default processor's fallback, an .env.local override, the empty fallback
# ---------------------------------------------------------------------------------------------------

check_section_start "V4 OPTIONAL ENV KEY" "${TAG_VALIDATE}" "e2e"

trap restore_example_env_local_and_release_rotation EXIT
move_example_env_local_aside

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . debug:parameters --format json 2>/dev/null"
OPTIONAL_DEFAULT_JSON_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | tr -d ' \n\t')"

REFRESH_DEFAULT_ENTRY_STRING="$(printf '%s' "${OPTIONAL_DEFAULT_JSON_STRING}" | grep -o '"name":"app.reporting.refresh_interval"[^}]*' | head -1 || true)"
# the fourth major's default is the Go field's, rendered as the typed duration and stated as the default
if grep -q '"value":"5m0s","isDefault":true' <<<"${REFRESH_DEFAULT_ENTRY_STRING}"; then
    check_pass "the unset APP_REPORTING_REFRESH_INTERVAL falls back to the default (5m0s, stated as the default)"
else
    check_fail "the fallback did not resolve to 5m: ${REFRESH_DEFAULT_ENTRY_STRING:-<entry missing>}"
fi

# the empty-string fallback is asserted on a key this run BLANKS rather than on one that happened to be
# absent from the committed .env. It used to read app.reporting.export_endpoint straight, which passed only
# because nothing had ever configured an export endpoint — a precondition the check did not state and could
# not defend, and which the first deployment to set the key would have broken. Blanking it here states it:
# what is under test is that %env(default::KEY)% answers "" for a key with no value, and the parameter is
# only the vehicle.
write_example_env_local "APP_REPORTING_EXPORT_ENDPOINT=\n"

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . debug:parameters --format json 2>/dev/null"
OPTIONAL_BLANKED_JSON_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | tr -d ' \n\t')"

EXPORT_ENDPOINT_ENTRY_STRING="$(printf '%s' "${OPTIONAL_BLANKED_JSON_STRING}" | grep -o '"name":"app.reporting.export_endpoint"[^}]*' | head -1 || true)"
# the fourth major marks the endpoint a secret, since it can carry a credential, and the dump states an empty secret
# as (empty) where a set one is masked
if grep -q '"value":"(empty)"' <<<"${EXPORT_ENDPOINT_ENTRY_STRING}" && grep -q '"isSecret":true' <<<"${EXPORT_ENDPOINT_ENTRY_STRING}"; then
    check_pass "the empty-string fallback resolves to an empty value for a blanked key, stated as (empty) on the secret it is"
else
    check_fail "the empty fallback did not resolve to an empty value: ${EXPORT_ENDPOINT_ENTRY_STRING:-<entry missing>}"
fi

move_example_env_local_aside

# melody resolves config from .env files, never the process environment, so the override lands in
# .env.local (git-ignored, restored by the trap)
write_example_env_local "APP_REPORTING_REFRESH_INTERVAL=90s\n"

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . debug:parameters --format json 2>/dev/null"
OPTIONAL_OVERRIDE_JSON_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | tr -d ' \n\t')"

REFRESH_OVERRIDE_ENTRY_STRING="$(printf '%s' "${OPTIONAL_OVERRIDE_JSON_STRING}" | grep -o '"name":"app.reporting.refresh_interval"[^}]*' | head -1 || true)"
if grep -q '"value":"90s"' <<<"${REFRESH_OVERRIDE_ENTRY_STRING}"; then
    check_pass "a defined APP_REPORTING_REFRESH_INTERVAL wins over the fallback (90s)"
else
    check_fail "the defined key did not win over the fallback: ${REFRESH_OVERRIDE_ENTRY_STRING:-<entry missing>}"
fi

restore_example_env_local
trap e2e_release_v4_journal_rotation EXIT

check_section_end "V4 OPTIONAL ENV KEY" "${TAG_VALIDATE}" "e2e"


# ---------------------------------------------------------------------------------------------------
# V4 DATABASE MIGRATIONS — the db:* family and the composition root run one migration over nine tables
# ---------------------------------------------------------------------------------------------------

check_section_start "V4 DATABASE MIGRATIONS" "${TAG_VALIDATE}" "e2e"

# THIS SECTION EMPTIES LIVE TABLES MID-FLIGHT: the rollback drops all nine tables of the v4 example's own
# melody_example_v4 database — the four catalogue ones, the identifier sequence, the journal, the two two-factor tables
# (enrollment and pending) and the welcome email delivery table. Every later step exists to put the state back — the next boot restores the
# schema, and the two resolutions after it reseed the catalogue and the user directory — so the section must
# run to its end whatever the intermediate verdicts, which check_fail already guarantees. The journal is
# append-only with no seeds and nobody is enrolled by default, so an empty journal and an empty enrollment
# table ARE their restored state. The framework's own tables are untouched: the outbox store and the audit
# registry open their schema through the module that owns it, and the set claims neither.
#
# This major differs from the two frozen ones in WHEN the set is applied. Its composition root is eager —
# the connection is dialled at boot and the two-factor build step applies the set there — where v1 and v2
# apply it lazily at the first repository resolution. So every command of this application boots over an
# up-to-date schema, and what the checks below read is the database itself rather than a command's word for
# it: the count of the example's own tables before and after each step.
#
# The nine are named one by one rather than matched on a prefix: the audit registry's own table is called
# melody_example_v4_audit and would be counted by any LIKE that catches the nine, while it belongs to the
# framework module that opens it and correctly survives a rollback of this set. Its survival is the check's
# quiet half — a set that had claimed it would take it down with the rest.
V4_EXAMPLE_TABLE_COUNT_STATEMENT_STRING="SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = 'melody_example_v4' AND table_name IN ('melody_example_v4_category', 'melody_example_v4_currency', 'melody_example_v4_product', 'melody_example_v4_user', 'melody_example_v4_identifier_sequence', 'melody_example_v4_catalog_journal', 'melody_example_v4_two_factor', 'melody_example_v4_two_factor_pending', 'melody_example_v4_welcome_email_delivery')"

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . db:init >/dev/null 2>&1; echo status=\$?"
if grep -q 'status=0' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v4 db:init is idempotent over the existing bookkeeping tables"
else
    check_fail "v4 db:init failed (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . db:migrate >/dev/null 2>&1; echo status=\$?"
if grep -q 'status=0' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v4 db:migrate answers success over the set the composition root already applied"
else
    check_fail "v4 db:migrate failed (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . db:status 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
V4_STATUS_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

if grep -q '0 pending' <<<"${V4_STATUS_OUTPUT_STRING}" && grep -q '20260907000001' <<<"${V4_STATUS_OUTPUT_STRING}"; then
    check_pass "v4 db:status reports the applied set by name with nothing pending"
else
    check_fail "v4 db:status does not report the applied set (${V4_STATUS_OUTPUT_STRING:-<empty>})"
fi

# the machine document is the half of the command family a person never reads: one closed json object on one
# line, keyed on stable names rather than on the headings the table renders, with the server's own identity
# beside the set. Only an application wired to a live database can answer it, which is why it is asserted
# here rather than in the package's own tests.
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . db:status --format=json 2>/dev/null | tail -1"
V4_STATUS_JSON_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | tr -d ' \n\t')"

# the applied list is asserted CLOSED — the opening brace of the migrations block, the one identifier, and
# the bracket and brace that end it — because the schema is ONE migration. Measured on the live document,
# an empty pending list is not rendered at all, so the closed list is what states that the set holds one
# migration and that it is applied; a check that only looked for the identifier somewhere in the document
# would pass over a set that had grown a second step.
if grep -q '"migrations":{"applied":\["20260907000001"\]}' <<<"${V4_STATUS_JSON_STRING}" \
    && grep -q '"database":"melody_example_v4"' <<<"${V4_STATUS_JSON_STRING}" \
    && grep -q '"error":null' <<<"${V4_STATUS_JSON_STRING}"; then
    check_pass "v4 db:status --format=json renders one document naming the set, the database and no error"
else
    check_fail "the v4 db:status machine document is not the expected envelope (${V4_STATUS_JSON_STRING:-<empty>})"
fi

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . db:unlock >/dev/null 2>&1; echo status=\$?"
if grep -q 'status=0' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v4 db:unlock clears the lock table over a database nobody is migrating"
else
    check_fail "v4 db:unlock failed (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . db:rollback 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
if grep -qi 'rolled back' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v4 db:rollback reverted the last group (the live tables are dropped until the next boot)"
else
    check_fail "v4 db:rollback did not report the reverted group (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

# read out of band, between the rollback and the next boot: this is the one window in which the drop is
# observable, because the very next application process applies the set again on its way up.
#
# One rollback clears the WHOLE schema, and that is a property of the schema being one migration rather
# than a hope about how a volume was provisioned. It did not hold while the schema was a set of steps: a
# development volume that already carried the tables when a later step was added held that step in a group
# of its own, and no number of rollbacks reached the older group — every invocation boots first, the
# composition root re-applies the pending step as a NEW group on its way up, and the rollback reverts that
# one. That whole class went away with the steps. What a volume carrying an OLDER set holds now is rows
# naming migrations this schema no longer has: bun ignores them, they never appear in db:status, and
# example:db:reset is what takes them away.
V4_TABLE_COUNT_AFTER_ROLLBACK_STRING="$(e2e_mysql_scalar "melody_example_v4" "${V4_EXAMPLE_TABLE_COUNT_STATEMENT_STRING}")"
if [[ "0" = "${V4_TABLE_COUNT_AFTER_ROLLBACK_STRING}" ]]; then
    check_pass "the v4 example tables are gone from mysql after the rollback (read out of band; the audit table, which the set does not own, stands)"
else
    check_fail "the rollback left ${V4_TABLE_COUNT_AFTER_ROLLBACK_STRING:-<no answer>} v4 example tables standing"
fi

# a fresh process resolves the product repository, which runs the same migration set programmatically and
# then reseeds the empty catalogue — the first-request tolerance the migration switch had to preserve. The
# boot has already recreated every table by this point; what this step adds is the seed, which belongs to
# the repository rather than to the set
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . product:list 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
if grep -q 'prod-1' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "a fresh v4 resolution migrated and reseeded the emptied catalogue (prod-1 is back)"
else
    check_fail "the fresh v4 resolution did not restore the catalogue (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

V4_TABLE_COUNT_AFTER_RESTORE_STRING="$(e2e_mysql_scalar "melody_example_v4" "${V4_EXAMPLE_TABLE_COUNT_STATEMENT_STRING}")"
if [[ "9" = "${V4_TABLE_COUNT_AFTER_RESTORE_STRING}" ]]; then
    check_pass "the operator's set and the application's are one: all nine tables are back (read out of band)"
else
    check_fail "the restored schema holds ${V4_TABLE_COUNT_AFTER_RESTORE_STRING:-<no answer>} of the nine v4 example tables"
fi

# the user table has no command of its own; resolving the user repository by name through debug:container
# is the one deterministic door that reseeds it, which the login flow of the dev-supervised app needs;
# the seeded rows are read back out of band, because a resolution that succeeds without reseeding
# exits 0 all the same and the failure would surface only as login failures in the next run
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . debug:container service.example.user_repository >/dev/null 2>&1; echo status=\$?"
V4_USER_ROW_COUNT_STRING="$(e2e_mysql_scalar "melody_example_v4" "SELECT COUNT(*) FROM melody_example_v4_user")"
if grep -q 'status=0' <<<"${RUN_IN_DEV_OUTPUT_STRING}" && [[ "${V4_USER_ROW_COUNT_STRING}" =~ ^[1-9][0-9]*$ ]]; then
    check_pass "resolving the v4 user repository reseeded the user directory (rows read out of band)"
else
    check_fail "the v4 user repository resolution did not restore the directory (status ${RUN_IN_DEV_OUTPUT_STRING:-<empty>}, rows ${V4_USER_ROW_COUNT_STRING:-<no answer>})"
fi

# the manager a status reads is chosen per call: --manager archive answers the archive's postgres where the bare
# command answers the catalogue's mysql, a manager the registry does not hold is one json failure document naming the
# registered ones, and the text form names the connection it reports as the migration's own
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . db:status --format=json 2>/dev/null | tr -d ' \n\t' | grep -o '\"port\":[0-9]*' | head -1 | sed 's/^/default_/'
    go run . db:status --manager archive --format=json 2>/dev/null | tr -d ' \n\t' | grep -o '\"port\":[0-9]*' | head -1 | sed 's/^/archive_/'
    go run . db:status --manager nope --format=json >/tmp/migrate-status.json 2>/dev/null
    echo \"unknown_manager_exit=\$?\"
    echo \"unknown_manager_documents=\$(grep -c '^{' /tmp/migrate-status.json)\"
    tr -d ' \n\t' </tmp/migrate-status.json | grep -o '\"error\":{\"code\":\"[^\"]*\"' | head -1 | sed 's/^/unknown_manager_/'
    if tr -d ' \n\t' </tmp/migrate-status.json | grep -q '\"registered\":\[\"archive\",\"default\"\],\"requested\":\"nope\"'; then echo unknown_manager_named=1; else echo unknown_manager_named=0; fi
    go run . db:status 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g' | grep -c '| manager *| default (dedicated migration connection)' | sed 's/^/dedicated_label=/'
    rm -f /tmp/migrate-status.json"
V4_MIGRATE_MANAGER_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
if grep -qx 'default_"port":3306' <<<"${V4_MIGRATE_MANAGER_STRING}" && grep -qx 'archive_"port":5432' <<<"${V4_MIGRATE_MANAGER_STRING}"; then
    check_pass "db:status --manager archive reports the archive's postgres (5432) where the bare command reports the catalogue's mysql (3306)"
else
    check_fail "--manager did not choose the database the status reads ($(printf '%s' "${V4_MIGRATE_MANAGER_STRING}" | grep -o '^\(default\|archive\)_.*' | tr '\n' ' '))"
fi

if grep -qx 'unknown_manager_exit=1' <<<"${V4_MIGRATE_MANAGER_STRING}" && grep -qx 'unknown_manager_documents=1' <<<"${V4_MIGRATE_MANAGER_STRING}" \
    && grep -qx 'unknown_manager_"error":{"code":"migrate.failed"' <<<"${V4_MIGRATE_MANAGER_STRING}" && grep -qx 'unknown_manager_named=1' <<<"${V4_MIGRATE_MANAGER_STRING}"; then
    check_pass "db:status --manager nope --format=json exits 1 with one failure document naming the registered managers and the one requested"
else
    check_fail "the unknown manager was not refused in one json document ($(printf '%s' "${V4_MIGRATE_MANAGER_STRING}" | grep -o '^unknown_manager_.*' | tr '\n' ' '))"
fi

if grep -qx 'dedicated_label=1' <<<"${V4_MIGRATE_MANAGER_STRING}"; then
    check_pass "db:status names the manager it reports as the migration's dedicated connection"
else
    check_fail "db:status did not label the dedicated migration connection ($(printf '%s' "${V4_MIGRATE_MANAGER_STRING}" | grep -o '^dedicated_label=.*'))"
fi

check_section_end "V4 DATABASE MIGRATIONS" "${TAG_VALIDATE}" "e2e"


# ---------------------------------------------------------------------------------------------------
# V4 MIGRATION LOCK HELD — a lock row another process left is waited on, then refused with its remedy
# ---------------------------------------------------------------------------------------------------

check_section_start "V4 MIGRATION LOCK HELD" "${TAG_VALIDATE}" "e2e"

# the lock is only waited on while there is something left to migrate, so the probe is a database of its own, empty,
# whose lock table holds the row a crashed migration leaves: the insert of the lock row answers the duplicate key the
# driver reports, which is read as a held lock and waited on for the whole window, and the refusal names the command
# that clears it. The row is read out of band afterwards — the refusal must not have taken it — and the database is
# dropped. The name falls under the grant the example databases carry, so the example's own user reaches it
V4_LOCK_PROBE_DATABASE_STRING="melody_example_v4_lockprobe"
e2e_mysql_scalar "mysql" "DROP DATABASE IF EXISTS \`${V4_LOCK_PROBE_DATABASE_STRING}\`; CREATE DATABASE \`${V4_LOCK_PROBE_DATABASE_STRING}\` CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci; CREATE TABLE \`${V4_LOCK_PROBE_DATABASE_STRING}\`.bun_migration_locks (id bigint NOT NULL AUTO_INCREMENT, table_name varchar(255) DEFAULT NULL, PRIMARY KEY (id), UNIQUE KEY table_name (table_name)); INSERT INTO \`${V4_LOCK_PROBE_DATABASE_STRING}\`.bun_migration_locks (table_name) VALUES ('bun_migrations')" >/dev/null
V4_LOCK_ROW_BEFORE_STRING="$(e2e_mysql_scalar "${V4_LOCK_PROBE_DATABASE_STRING}" "SELECT COUNT(*) FROM bun_migration_locks")"

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "WORK_DIRECTORY=/tmp/example-lock-held-e2e
    rm -rf \"\${WORK_DIRECTORY}\"
    mkdir -p \"\${WORK_DIRECTORY}\"
    if ! go build -o \"\${WORK_DIRECTORY}/example-lock\" . >/tmp/example-lock-build.log 2>&1; then
        echo build_failed=1
        exit 0
    fi
    cp .env \"\${WORK_DIRECTORY}/.env\"
    cp -r public \"\${WORK_DIRECTORY}/public\"
    cd \"\${WORK_DIRECTORY}\" || exit 1
    printf 'MYSQL_DATABASE=${V4_LOCK_PROBE_DATABASE_STRING}\n' > .env.local
    STARTED_AT=\$(date +%s)
    timeout 90 ./example-lock app:info >/tmp/example-lock.log 2>&1
    echo \"lock_exit=\$?\"
    echo \"lock_waited_seconds=\$(( \$(date +%s) - STARTED_AT ))\"
    if grep -q '^melody: exiting with code 1 after unrecovered error: migration: the migration lock is held' /tmp/example-lock.log; then echo lock_refusal_certified=1; else echo lock_refusal_certified=0; fi
    if grep -q 'the migration lock is held.*\"unlockCommand\":\"db:unlock\"' var/log/dev.log 2>/dev/null; then echo lock_remedy_journaled=1; else echo lock_remedy_journaled=0; fi
    cd / && rm -rf \"\${WORK_DIRECTORY}\" /tmp/example-lock.log /tmp/example-lock-build.log"
V4_LOCK_HELD_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
V4_LOCK_ROW_AFTER_STRING="$(e2e_mysql_scalar "${V4_LOCK_PROBE_DATABASE_STRING}" "SELECT COUNT(*) FROM bun_migration_locks")"
e2e_mysql_scalar "mysql" "DROP DATABASE IF EXISTS \`${V4_LOCK_PROBE_DATABASE_STRING}\`" >/dev/null
printf '%s\n' "${V4_LOCK_HELD_OUTPUT_STRING}"

V4_LOCK_WAITED_STRING="$(printf '%s' "${V4_LOCK_HELD_OUTPUT_STRING}" | grep -o '^lock_waited_seconds=[0-9]*' | cut -d= -f2 || true)"
if [[ "1" == "${V4_LOCK_ROW_BEFORE_STRING}" ]] && grep -qx 'lock_exit=1' <<<"${V4_LOCK_HELD_OUTPUT_STRING}" \
    && [[ "${V4_LOCK_WAITED_STRING}" =~ ^[0-9]+$ ]] && [[ 25 -le ${V4_LOCK_WAITED_STRING} ]] \
    && grep -qx 'lock_refusal_certified=1' <<<"${V4_LOCK_HELD_OUTPUT_STRING}" && grep -qx 'lock_remedy_journaled=1' <<<"${V4_LOCK_HELD_OUTPUT_STRING}" \
    && [[ "1" == "${V4_LOCK_ROW_AFTER_STRING}" ]]; then
    check_pass "a lock row left in an unmigrated database is waited on for ${V4_LOCK_WAITED_STRING}s, then refused with exit 1 naming db:unlock, the row left in place (read out of band)"
else
    check_fail "the held migration lock was not waited on and refused with its remedy (row before ${V4_LOCK_ROW_BEFORE_STRING:-?}, after ${V4_LOCK_ROW_AFTER_STRING:-?}; $(printf '%s' "${V4_LOCK_HELD_OUTPUT_STRING}" | grep -o '^lock_[a-z_]*=.*' | tr '\n' ' '))"
fi

check_section_end "V4 MIGRATION LOCK HELD" "${TAG_VALIDATE}" "e2e"


# ---------------------------------------------------------------------------------------------------
# V4 SCHEMA DRIFT — a volume in another shape than the code is refused by name, not answered with a 500
# ---------------------------------------------------------------------------------------------------

check_section_start "V4 SCHEMA DRIFT" "${TAG_VALIDATE}" "e2e"

# The example's schema is ONE migration recorded as applied by name, and its tables are created IF NOT EXISTS,
# so a volume provisioned before a column was added passes the set untouched. Measured before this section was
# written: the currency column added in the same change made the live harness read a product as a 500, the
# journal saying "Unknown column". The section puts the live volume in that shape on purpose — the column
# dropped out of band — and requires a command that reaches the catalogue to refuse it by name, then resets and
# requires the same command to run.
e2e_mysql_scalar "melody_example_v4" "ALTER TABLE melody_example_v4_currency DROP COLUMN provider_rate_as_of" >/dev/null

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "set -o pipefail; go run . product:list 2>&1 | sed 's/\x1b\[[0-9;]*m//g'"
if [[ 0 -ne ${RUN_IN_DEV_STATUS_INTEGER} ]] \
    && grep -q 'melody_example_v4_currency lacks provider_rate_as_of' <<<"${RUN_IN_DEV_OUTPUT_STRING}" \
    && grep -q 'run example:db:reset --force' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v4 product:list over a volume lacking a column refuses it by table and column and names the reset"
else
    check_fail "v4 product:list over a volume lacking provider_rate_as_of answered status ${RUN_IN_DEV_STATUS_INTEGER}: ${RUN_IN_DEV_OUTPUT_STRING:-<empty>}"
fi

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . example:db:reset --force >/dev/null 2>&1"
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "set -o pipefail; go run . product:list 2>&1 | sed 's/\x1b\[[0-9;]*m//g'"
if [[ 0 -eq ${RUN_IN_DEV_STATUS_INTEGER} ]]; then
    check_pass "v4 product:list runs again once example:db:reset --force brought the volume to the present schema"
else
    check_fail "v4 product:list after the reset answered status ${RUN_IN_DEV_STATUS_INTEGER}: ${RUN_IN_DEV_OUTPUT_STRING:-<empty>}"
fi

# the columns alone do not show a key or a constraint changed under the same names, which is how the amended
# migration reaches a volume built before it: the set records the hash of the statements it built the volume
# with, and a volume holding another hash is refused by name. The section writes another hash out of band.
e2e_mysql_scalar "melody_example_v4" "UPDATE melody_example_v4_schema_fingerprint SET fingerprint = REPEAT('0', 64) WHERE set_name = 'catalogue'" >/dev/null

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "set -o pipefail; go run . product:list 2>&1 | sed 's/\x1b\[[0-9;]*m//g'"
if [[ 0 -ne ${RUN_IN_DEV_STATUS_INTEGER} ]] \
    && grep -q 'built from another schema than this code' <<<"${RUN_IN_DEV_OUTPUT_STRING}" \
    && grep -q 'run example:db:reset --force' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v4 product:list over a volume built from another schema refuses it by its fingerprint and names the reset"
else
    check_fail "v4 product:list over a volume with another fingerprint answered status ${RUN_IN_DEV_STATUS_INTEGER}: ${RUN_IN_DEV_OUTPUT_STRING:-<empty>}"
fi

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . example:db:reset --force >/dev/null 2>&1"
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "set -o pipefail; go run . product:list 2>&1 | sed 's/\x1b\[[0-9;]*m//g'"
if [[ 0 -eq ${RUN_IN_DEV_STATUS_INTEGER} ]]; then
    check_pass "v4 product:list runs again once example:db:reset --force rebuilt the volume under this code's fingerprint"
else
    check_fail "v4 product:list after the fingerprint reset answered status ${RUN_IN_DEV_STATUS_INTEGER}: ${RUN_IN_DEV_OUTPUT_STRING:-<empty>}"
fi

check_section_end "V4 SCHEMA DRIFT" "${TAG_VALIDATE}" "e2e"


# ---------------------------------------------------------------------------------------------------
# V4 CACHE CLEAR — the cache emptied by a door of its own, without the reset's two databases
# ---------------------------------------------------------------------------------------------------

check_section_start "V4 CACHE CLEAR" "${TAG_VALIDATE}" "e2e"

# a probe is planted beside every product list found, one per layout token, so the current token's is among them
V4_CACHE_NAMESPACE_PLANT_COMMAND_STRING='L="melody-example-v4:cache:*:catalogue:product-list"; for K in $(printf "*2\r\n\$4\r\nKEYS\r\n\$${#L}\r\n${L}\r\n" | nc -w 2 redis 6379 | tr -d "\r" | grep -v "^[*$]"); do Q="${K%catalogue:product-list}currency:zz-e2e-namespace-probe"; printf "*5\r\n\$3\r\nSET\r\n\$${#Q}\r\n${Q}\r\n\$5\r\nprobe\r\n\$2\r\nEX\r\n\$3\r\n600\r\n" | nc -w 2 redis 6379 >/dev/null; done'
V4_CACHE_NAMESPACE_COUNT_COMMAND_STRING='L="melody-example-v4:cache:*:catalogue:product-list"; Q="melody-example-v4:cache:*:currency:zz-e2e-namespace-probe"; printf "lists=%s probes=%s\n" "$(printf "*2\r\n\$4\r\nKEYS\r\n\$${#L}\r\n${L}\r\n" | nc -w 2 redis 6379 | head -1 | tr -d "\r*")" "$(printf "*2\r\n\$4\r\nKEYS\r\n\$${#Q}\r\n${Q}\r\n" | nc -w 2 redis 6379 | head -1 | tr -d "\r*")"'
V4_CACHE_NAMESPACE_UNLINK_COMMAND_STRING='Q="melody-example-v4:cache:*:currency:zz-e2e-namespace-probe"; for K in $(printf "*2\r\n\$4\r\nKEYS\r\n\$${#Q}\r\n${Q}\r\n" | nc -w 2 redis 6379 | tr -d "\r" | grep -v "^[*$]"); do printf "*2\r\n\$6\r\nUNLINK\r\n\$${#K}\r\n${K}\r\n" | nc -w 2 redis 6379 >/dev/null; done'
v4_cache_namespace_count() {
    printf '%s' "${2}" | grep -o "${1}=[0-9]*" | tail -1 | cut -d= -f2 || true
}

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . product:list >/dev/null 2>&1; ${V4_CACHE_NAMESPACE_PLANT_COMMAND_STRING}; ${V4_CACHE_NAMESPACE_COUNT_COMMAND_STRING}"
V4_CACHE_NAMESPACE_LISTS_BEFORE_STRING="$(v4_cache_namespace_count lists "${RUN_IN_DEV_OUTPUT_STRING}")"
V4_CACHE_NAMESPACE_PROBES_BEFORE_STRING="$(v4_cache_namespace_count probes "${RUN_IN_DEV_OUTPUT_STRING}")"

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "set -o pipefail; go run . example:cache:clear --namespace currency 2>&1 | sed 's/\x1b\[[0-9;]*m//g'; ${V4_CACHE_NAMESPACE_COUNT_COMMAND_STRING}"
V4_CACHE_NAMESPACE_CURRENCY_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
V4_CACHE_NAMESPACE_LISTS_KEPT_STRING="$(v4_cache_namespace_count lists "${RUN_IN_DEV_OUTPUT_STRING}")"
V4_CACHE_NAMESPACE_PROBES_CLEARED_STRING="$(v4_cache_namespace_count probes "${RUN_IN_DEV_OUTPUT_STRING}")"

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . example:cache:clear --namespace catalogue >/dev/null 2>&1; ${V4_CACHE_NAMESPACE_COUNT_COMMAND_STRING}; ${V4_CACHE_NAMESPACE_UNLINK_COMMAND_STRING}"
V4_CACHE_NAMESPACE_LISTS_CLEARED_STRING="$(v4_cache_namespace_count lists "${RUN_IN_DEV_OUTPUT_STRING}")"
V4_CACHE_NAMESPACE_PROBES_KEPT_STRING="$(v4_cache_namespace_count probes "${RUN_IN_DEV_OUTPUT_STRING}")"

if grep -q 'cache cleared: the currency namespace alone of the shared cache' <<<"${V4_CACHE_NAMESPACE_CURRENCY_OUTPUT_STRING}" \
    && [[ "${V4_CACHE_NAMESPACE_LISTS_BEFORE_STRING}" =~ ^[0-9]+$ ]] && [[ "${V4_CACHE_NAMESPACE_PROBES_BEFORE_STRING}" =~ ^[0-9]+$ ]] \
    && [[ 0 -lt ${V4_CACHE_NAMESPACE_LISTS_BEFORE_STRING} ]] && [[ "${V4_CACHE_NAMESPACE_LISTS_BEFORE_STRING}" == "${V4_CACHE_NAMESPACE_PROBES_BEFORE_STRING}" ]] \
    && [[ "${V4_CACHE_NAMESPACE_LISTS_BEFORE_STRING}" == "${V4_CACHE_NAMESPACE_LISTS_KEPT_STRING}" ]] \
    && [[ "$((V4_CACHE_NAMESPACE_PROBES_BEFORE_STRING - 1))" == "${V4_CACHE_NAMESPACE_PROBES_CLEARED_STRING}" ]] \
    && [[ "$((V4_CACHE_NAMESPACE_LISTS_BEFORE_STRING - 1))" == "${V4_CACHE_NAMESPACE_LISTS_CLEARED_STRING}" ]] \
    && [[ "${V4_CACHE_NAMESPACE_PROBES_CLEARED_STRING}" == "${V4_CACHE_NAMESPACE_PROBES_KEPT_STRING}" ]]; then
    check_pass "v4 example:cache:clear --namespace empties one namespace and leaves the other (lists ${V4_CACHE_NAMESPACE_LISTS_BEFORE_STRING} -> ${V4_CACHE_NAMESPACE_LISTS_KEPT_STRING} -> ${V4_CACHE_NAMESPACE_LISTS_CLEARED_STRING}, currency probes ${V4_CACHE_NAMESPACE_PROBES_BEFORE_STRING} -> ${V4_CACHE_NAMESPACE_PROBES_CLEARED_STRING} -> ${V4_CACHE_NAMESPACE_PROBES_KEPT_STRING})"
else
    check_fail "v4 example:cache:clear --namespace did not keep the other namespace (lists ${V4_CACHE_NAMESPACE_LISTS_BEFORE_STRING:-?} -> ${V4_CACHE_NAMESPACE_LISTS_KEPT_STRING:-?} -> ${V4_CACHE_NAMESPACE_LISTS_CLEARED_STRING:-?}, probes ${V4_CACHE_NAMESPACE_PROBES_BEFORE_STRING:-?} -> ${V4_CACHE_NAMESPACE_PROBES_CLEARED_STRING:-?} -> ${V4_CACHE_NAMESPACE_PROBES_KEPT_STRING:-?}: ${V4_CACHE_NAMESPACE_CURRENCY_OUTPUT_STRING:-<empty>})"
fi

# the count is read out of redis over RESP by the dev container's nc, so the check does not trust the line the
# command prints about itself. The pattern ends on the product list's own key and matches it under EVERY layout
# token, so an entry an older build left orphaned is counted before and after alike: what the check owns is that
# the entry THIS build cached is gone, which is "after is smaller than before", not a number
V4_CACHE_PRODUCT_LIST_COUNT_COMMAND_STRING='P="melody-example-v4:cache:*:catalogue:product-list"; printf "*2\r\n\$4\r\nKEYS\r\n\$${#P}\r\n${P}\r\n" | nc -w 2 redis 6379 | head -1 | tr -d "\r*"'

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . product:list >/dev/null 2>&1; ${V4_CACHE_PRODUCT_LIST_COUNT_COMMAND_STRING}"
V4_CACHE_COUNT_BEFORE_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "set -o pipefail; go run . example:cache:clear 2>&1 | sed 's/\x1b\[[0-9;]*m//g'"
if [[ 0 -eq ${RUN_IN_DEV_STATUS_INTEGER} ]] && grep -q 'cache cleared: the shared cache' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v4 example:cache:clear exits zero and says it cleared the shared cache"
else
    check_fail "v4 example:cache:clear did not report a cleared shared cache (status ${RUN_IN_DEV_STATUS_INTEGER}: ${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "${V4_CACHE_PRODUCT_LIST_COUNT_COMMAND_STRING}"
V4_CACHE_COUNT_AFTER_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
if [[ "${V4_CACHE_COUNT_BEFORE_STRING}" =~ ^[0-9]+$ ]] && [[ "${V4_CACHE_COUNT_AFTER_STRING}" =~ ^[0-9]+$ ]] \
    && [[ 0 -lt ${V4_CACHE_COUNT_BEFORE_STRING} ]] && [[ ${V4_CACHE_COUNT_AFTER_STRING} -lt ${V4_CACHE_COUNT_BEFORE_STRING} ]]; then
    check_pass "v4 example:cache:clear removed the product list a listing had cached (read out of redis: ${V4_CACHE_COUNT_BEFORE_STRING} -> ${V4_CACHE_COUNT_AFTER_STRING})"
else
    check_fail "v4 example:cache:clear left the cached product list standing (read out of redis: ${V4_CACHE_COUNT_BEFORE_STRING:-<no answer>} -> ${V4_CACHE_COUNT_AFTER_STRING:-<no answer>})"
fi

# eight signed listings race on the empty key: Remember runs the loader on one of them and hands its answer to the
# other seven, so the database sees ONE execution of the listing's select, read out of performance_schema as root
# beside the one key the race left in redis. With the stampede protection switched off the same race runs the select
# four to seven times, which is what makes the single execution the coalescing's doing and not the requests' pacing
V4_CACHE_LIST_DIGEST_STATEMENT_STRING="SELECT COALESCE(SUM(COUNT_STAR),0) FROM performance_schema.events_statements_summary_by_digest WHERE SCHEMA_NAME='melody_example_v4' AND DIGEST_TEXT LIKE 'SELECT%FROM \`melody_example_v4_product\` AS \`product\` ORDER BY%'"
V4_CACHE_PRODUCT_LIST_KEYS_COMMAND_STRING='P="melody-example-v4:cache:*:catalogue:product-list"; printf "*2\r\n\$4\r\nKEYS\r\n\$${#P}\r\n${P}\r\n" | nc -w 2 redis 6379 | tr -d "\r" | grep -v "^[*$]" | sort'

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . example:cache:clear >/dev/null 2>&1; ${V4_CACHE_PRODUCT_LIST_KEYS_COMMAND_STRING}"
V4_CACHE_KEYS_AFTER_CLEAR_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
V4_CACHE_DIGEST_BEFORE_STRING="$(e2e_mysql_scalar "melody_example_v4" "${V4_CACHE_LIST_DIGEST_STATEMENT_STRING}")"

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "${EXAMPLE_SIGN_IN_SNIPPET}
    for _ in 1 2 3 4 5 6 7 8; do
        wget -q -O /dev/null --header=\"\${SESSION_COOKIE_HEADER}\" --header='Accept: application/json' \"\${EXAMPLE_V4_BASE_URL}/products/api/read/\" 2>/dev/null &
    done
    wait
${EXAMPLE_SIGN_OUT_SNIPPET}
    ${V4_CACHE_PRODUCT_LIST_KEYS_COMMAND_STRING}"
V4_CACHE_KEYS_AFTER_RACE_STRING="$(printf '%s\n' "${RUN_IN_DEV_OUTPUT_STRING}" | grep 'catalogue:product-list' || true)"
V4_CACHE_DIGEST_AFTER_STRING="$(e2e_mysql_scalar "melody_example_v4" "${V4_CACHE_LIST_DIGEST_STATEMENT_STRING}")"
V4_CACHE_FRESH_KEY_STRING="$(comm -13 <(printf '%s\n' "${V4_CACHE_KEYS_AFTER_CLEAR_STRING}" | grep 'catalogue:product-list' | sort) <(printf '%s\n' "${V4_CACHE_KEYS_AFTER_RACE_STRING}" | sort) || true)"
V4_CACHE_FRESH_KEY_COUNT_INTEGER="$(printf '%s' "${V4_CACHE_FRESH_KEY_STRING}" | grep -c 'catalogue:product-list' || true)"

if [[ "${V4_CACHE_DIGEST_BEFORE_STRING}" =~ ^[0-9]+$ ]] && [[ "${V4_CACHE_DIGEST_AFTER_STRING}" =~ ^[0-9]+$ ]] \
    && [[ 1 -eq $((V4_CACHE_DIGEST_AFTER_STRING - V4_CACHE_DIGEST_BEFORE_STRING)) ]] && [[ 1 -eq ${V4_CACHE_FRESH_KEY_COUNT_INTEGER} ]]; then
    check_pass "eight concurrent listings on an empty cache ran the listing's select once and left one key (read out of performance_schema and redis)"
else
    check_fail "the concurrent listings were not coalesced (select executions ${V4_CACHE_DIGEST_BEFORE_STRING:-?} -> ${V4_CACHE_DIGEST_AFTER_STRING:-?}, fresh keys ${V4_CACHE_FRESH_KEY_COUNT_INTEGER:-?})"
fi

# a payload the serializer cannot decode is a miss, not a failure: a corrupt value planted out of band under the key
# the race just filled is answered by recomputing, and the recompute's write replaces it, so the listing answers 200
# and the key holds a value of another length afterwards
V4_CACHE_CORRUPT_PAYLOAD_STRING='not-a-gob-payload'
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "K='$(head -1 <<<"${V4_CACHE_FRESH_KEY_STRING}")'
    V='${V4_CACHE_CORRUPT_PAYLOAD_STRING}'
    printf \"*3\r\n\\\$3\r\nSET\r\n\\\$\${#K}\r\n\${K}\r\n\\\$\${#V}\r\n\${V}\r\n\" | nc -w 2 redis 6379 | tr -d '\r' | sed 's/^/planted=/'
    printf \"*2\r\n\\\$6\r\nSTRLEN\r\n\\\$\${#K}\r\n\${K}\r\n\" | nc -w 2 redis 6379 | tr -d '\r:' | sed 's/^/length_planted=/'
${EXAMPLE_SIGN_IN_SNIPPET}
    wget -q -O- --header=\"\${SESSION_COOKIE_HEADER}\" --header='Accept: application/json' \"\${EXAMPLE_V4_BASE_URL}/products/api/read/\" 2>/dev/null | grep -o '\"success\":true' | head -1 | sed 's/^/listing=/'
${EXAMPLE_SIGN_OUT_SNIPPET}
    printf \"*2\r\n\\\$6\r\nSTRLEN\r\n\\\$\${#K}\r\n\${K}\r\n\" | nc -w 2 redis 6379 | tr -d '\r:' | sed 's/^/length_healed=/'"
V4_CACHE_HEAL_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
V4_CACHE_LENGTH_PLANTED_STRING="$(printf '%s' "${V4_CACHE_HEAL_OUTPUT_STRING}" | grep -o '^length_planted=[0-9]*' | cut -d= -f2 || true)"
V4_CACHE_LENGTH_HEALED_STRING="$(printf '%s' "${V4_CACHE_HEAL_OUTPUT_STRING}" | grep -o '^length_healed=[0-9]*' | cut -d= -f2 || true)"
if grep -q '^planted=+OK' <<<"${V4_CACHE_HEAL_OUTPUT_STRING}" && [[ "${#V4_CACHE_CORRUPT_PAYLOAD_STRING}" == "${V4_CACHE_LENGTH_PLANTED_STRING}" ]] \
    && grep -q '^listing="success":true' <<<"${V4_CACHE_HEAL_OUTPUT_STRING}" \
    && [[ "${V4_CACHE_LENGTH_HEALED_STRING}" =~ ^[0-9]+$ ]] && [[ 0 -lt ${V4_CACHE_LENGTH_HEALED_STRING} ]] && [[ "${V4_CACHE_LENGTH_PLANTED_STRING}" != "${V4_CACHE_LENGTH_HEALED_STRING}" ]]; then
    check_pass "a corrupt payload planted under the product list is answered as a miss and replaced (${V4_CACHE_LENGTH_PLANTED_STRING} -> ${V4_CACHE_LENGTH_HEALED_STRING} bytes, listing 200)"
else
    check_fail "the corrupt payload did not heal (${V4_CACHE_HEAL_OUTPUT_STRING:-<empty>})"
fi

# a product read counts itself on the product view store's own increment, under melody-example-v4:product_view: with no
# layout token: three reads of one product answer counts two apart between the first and the third, the counter is read
# out of redis as the decimal text of the last answer, and a read of an absent product leaves no counter behind
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "${EXAMPLE_SIGN_IN_SNIPPET}
    for READ in 1 2 3; do
        wget -q -O- --header=\"\${SESSION_COOKIE_HEADER}\" --header='Accept: application/json' \"\${EXAMPLE_V4_BASE_URL}/products/api/read/prod-1/\" 2>/dev/null | grep -o '\"views\":[0-9]*' | head -1 | sed \"s/^\\\"views\\\":/views_\${READ}=/\"
    done
    wget -q -O /dev/null --header=\"\${SESSION_COOKIE_HEADER}\" --header='Accept: application/json' \"\${EXAMPLE_V4_BASE_URL}/products/api/read/zz-e2e-absent-product/\" 2>/dev/null
${EXAMPLE_SIGN_OUT_SNIPPET}
    P='melody-example-v4:product_view:product-views-prod-1'
    K=\$(printf \"*2\r\n\\\$4\r\nKEYS\r\n\\\$\${#P}\r\n\${P}\r\n\" | nc -w 2 redis 6379 | tr -d '\r' | grep -v '^[*\$]' | head -1)
    printf \"*2\r\n\\\$3\r\nGET\r\n\\\$\${#K}\r\n\${K}\r\n\" | nc -w 2 redis 6379 | tr -d '\r' | grep -v '^\\\$' | head -1 | sed 's/^/stored=/'
    A='melody-example-v4:product_view:product-views-zz-e2e-absent-product'
    printf \"*2\r\n\\\$4\r\nKEYS\r\n\\\$\${#A}\r\n\${A}\r\n\" | nc -w 2 redis 6379 | head -1 | tr -d '\r*' | sed 's/^/absent_keys=/'"
V4_PRODUCT_VIEWS_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
v4_product_views_value() {
    printf '%s' "${V4_PRODUCT_VIEWS_STRING}" | grep -o "^${1}=[0-9]*" | head -1 | cut -d= -f2 || true
}
V4_PRODUCT_VIEWS_FIRST_STRING="$(v4_product_views_value views_1)"
V4_PRODUCT_VIEWS_THIRD_STRING="$(v4_product_views_value views_3)"
if [[ "${V4_PRODUCT_VIEWS_FIRST_STRING}" =~ ^[0-9]+$ ]] && [[ "${V4_PRODUCT_VIEWS_THIRD_STRING}" =~ ^[0-9]+$ ]] \
    && [[ 2 -eq $((V4_PRODUCT_VIEWS_THIRD_STRING - V4_PRODUCT_VIEWS_FIRST_STRING)) ]] \
    && [[ "${V4_PRODUCT_VIEWS_THIRD_STRING}" == "$(v4_product_views_value stored)" ]] \
    && [[ "0" == "$(v4_product_views_value absent_keys)" ]]; then
    check_pass "three reads of prod-1 count ${V4_PRODUCT_VIEWS_FIRST_STRING} -> ${V4_PRODUCT_VIEWS_THIRD_STRING}, the counter read out of redis holds the last, and an absent product leaves none"
else
    check_fail "the product view counter did not hold ($(printf '%s' "${V4_PRODUCT_VIEWS_STRING}" | grep -o '^\(views_[0-9]\|stored\|absent_keys\)=[0-9]*' | tr '\n' ' '))"
fi

check_section_end "V4 CACHE CLEAR" "${TAG_VALIDATE}" "e2e"


# ---------------------------------------------------------------------------------------------------
# V4 PLATFORM CHECK — the readiness door takes the shared lock and leaves no object behind
# ---------------------------------------------------------------------------------------------------

check_section_start "V4 PLATFORM CHECK" "${TAG_VALIDATE}" "e2e"

# the door takes the redis lease named example.platform.check before it touches storage, so a lease another holder
# owns turns it away with 409, the one status only a refused acquire answers; the lease is planted out of band over RESP with a token of the harness's own and
# removed after, and the 200 on either side of it is the control. The storage half is read out of band too: the
# probe object the door writes and deletes must be absent from the bucket afterwards, read unsigned from localstack,
# where an object the harness put there itself reads 200 through the same request
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "${EXAMPLE_SIGN_IN_SNIPPET}
    platform_status() {
        wget -q -S -O /dev/null --post-data='' --header=\"\${SESSION_COOKIE_HEADER}\" --header=\"\${CSRF_HEADER}\" --header='Accept: application/json' \"\${EXAMPLE_V4_BASE_URL}/platform/check\" 2>&1 | sed -n 's/^ *HTTP\/[0-9.]* \([0-9]*\).*/\1/p' | head -1
    }
${RAW_STATUS_SNIPPET}
    redis_command() {
        ARGUMENTS=\"*\$#\r\n\"
        for ARGUMENT in \"\$@\"; do
            ARGUMENTS=\"\${ARGUMENTS}\\\$\${#ARGUMENT}\r\n\${ARGUMENT}\r\n\"
        done
        printf \"\${ARGUMENTS}\" | nc -w 2 redis 6379 | tr -d '\r'
    }
    echo \"platform_before=\$(platform_status)\"
    echo \"lease_planted=\$(redis_command SET melody-example-v4:lock:example.platform.check held-by-the-e2e-harness NX PX 15000)\"
    echo \"platform_held=\$(platform_status)\"
    echo \"lease_removed=\$(redis_command DEL melody-example-v4:lock:example.platform.check)\"
    echo \"platform_after=\$(platform_status)\"
${EXAMPLE_SIGN_OUT_SNIPPET}
    BUCKET=\$(grep '^S3_BUCKET=' .env | cut -d= -f2)
    echo \"probe_object=\$(wget -q -S -O /dev/null \"http://localstack:4566/\${BUCKET}/example/platform-check.txt\" 2>&1 | sed -n 's/^ *HTTP\/[0-9.]* \([0-9]*\).*/\1/p' | head -1)\"
    echo \"control_put=\$(raw_status localstack:4566 'PUT /%s/example/e2e-platform-control.txt HTTP/1.1\r\nHost: localstack:4566\r\nContent-Length: 7\r\nConnection: close\r\n\r\ncontrol' \"\${BUCKET}\")\"
    echo \"control_object=\$(wget -q -S -O /dev/null \"http://localstack:4566/\${BUCKET}/example/e2e-platform-control.txt\" 2>&1 | sed -n 's/^ *HTTP\/[0-9.]* \([0-9]*\).*/\1/p' | head -1)\"
    echo \"control_delete=\$(raw_status localstack:4566 'DELETE /%s/example/e2e-platform-control.txt HTTP/1.1\r\nHost: localstack:4566\r\nConnection: close\r\n\r\n' \"\${BUCKET}\")\"
    echo \"control_removed=\$(wget -q -S -O /dev/null \"http://localstack:4566/\${BUCKET}/example/e2e-platform-control.txt\" 2>&1 | sed -n 's/^ *HTTP\/[0-9.]* \([0-9]*\).*/\1/p' | head -1)\""
V4_PLATFORM_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
printf '%s\n' "${V4_PLATFORM_OUTPUT_STRING}"

platform_output_has() {
    grep -qx "${1}" <<<"${V4_PLATFORM_OUTPUT_STRING}"
}

if platform_output_has 'platform_before=200' && platform_output_has 'lease_planted=+OK' && platform_output_has 'platform_held=409' \
    && platform_output_has 'lease_removed=:1' && platform_output_has 'platform_after=200'; then
    check_pass "the platform check answers 409 while its lease is held out of band, and 200 on either side of it"
else
    check_fail "the platform check did not honour the held lease ($(printf '%s' "${V4_PLATFORM_OUTPUT_STRING}" | grep -o '^\(platform\|lease\)_[a-z_]*=.*' | tr '\n' ' '))"
fi

# the control's own writes are read before the bucket is: each holds the connection open until localstack has
# answered, so a read of the control can never race the write it follows, and a refused write names itself
if platform_output_has 'control_put=200' && platform_output_has 'control_delete=204'; then
    check_pass "the harness's control object was written and deleted, localstack answering 200 and 204"
else
    check_fail "the control object's writes were not answered as expected ($(printf '%s' "${V4_PLATFORM_OUTPUT_STRING}" | grep -o '^control_\(put\|delete\)=.*' | tr '\n' ' '), wanted control_put=200 control_delete=204)"
fi

if platform_output_has 'probe_object=404' && platform_output_has 'control_object=200' && platform_output_has 'control_removed=404'; then
    check_pass "the platform check left no probe object in the bucket, where an object the harness put there reads back (read out of band)"
else
    check_fail "the bucket read did not show the probe object gone beside a visible control ($(printf '%s' "${V4_PLATFORM_OUTPUT_STRING}" | grep -o '^\(probe\|control\)_\(object\|removed\)=.*' | tr '\n' ' '))"
fi

check_section_end "V4 PLATFORM CHECK" "${TAG_VALIDATE}" "e2e"


# ---------------------------------------------------------------------------------------------------
# V4 MAILER DELIVERY — the welcome email sent again hands one message to the smtp relay, read back out of mailpit
# ---------------------------------------------------------------------------------------------------

check_section_start "V4 MAILER DELIVERY" "${TAG_VALIDATE}" "e2e"

# the command's own exit is not the evidence: the relay's inbox is, read over mailpit's api by the welcome
# email's recipient and subject, every earlier match deleted first, so a message another run left cannot answer
# for this one. The parsed message carries both bodies, decoded, and the raw source their structure. The message
# is deleted after, so the inbox is left as it was found
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "${RAW_STATUS_SNIPPET}
    QUERY='to:user@example.test%20subject:%22Welcome%20to%20the%20Melody%20shop%22'
    echo \"mail_cleared=\$(raw_status mailpit:8025 'DELETE /api/v1/search?query=%s HTTP/1.1\r\nHost: mailpit\r\nConnection: close\r\n\r\n' \"\${QUERY}\")\"
    go run . example:welcome:resend --timeout 20s user-1 >/tmp/mailer-send.log 2>&1
    echo \"send_exit=\$?\"
    SEARCH=''
    for _ in \$(seq 1 25); do
        SEARCH=\$(wget -q -O - \"\${MAILPIT_API_URL}/api/v1/search?query=\${QUERY}\" 2>/dev/null)
        if printf '%s' \"\${SEARCH}\" | grep -q '\"messages_count\":1'; then
            break
        fi
        sleep 0.2
    done
    printf '%s' \"\${SEARCH}\" | grep -o '\"messages_count\":[0-9]*' | sed 's/^\"messages_count\":/received=/'
    ID=\$(printf '%s' \"\${SEARCH}\" | grep -o '\"ID\":\"[^\"]*\"' | head -1 | cut -d'\"' -f4)
    MESSAGE=\$(wget -q -O - \"\${MAILPIT_API_URL}/api/v1/message/\${ID}\" 2>/dev/null)
    if printf '%s' \"\${MESSAGE}\" | grep -q '\"Text\":\"Hello user,'; then echo text_body=1; else echo text_body=0; fi
    if printf '%s' \"\${MESSAGE}\" | sed -n 's/.*\"HTML\":\"\(.*\)\",\"Size\".*/\1/p' | grep -q 'Hello user,'; then echo html_body=1; else echo html_body=0; fi
    RAW=\$(wget -q -O - \"\${MAILPIT_API_URL}/api/v1/message/\${ID}/raw\" 2>/dev/null)
    printf '%s\n' \"\${RAW}\" | grep -i '^Content-Type:' | sed 's/;.*//' | tr -d '\r' | tr '\n' ',' | sed 's/^/structure=/'
    echo
    BODY=\"{\\\"IDs\\\":[\\\"\${ID}\\\"]}\"
    echo \"mail_removed=\$(raw_status mailpit:8025 'DELETE /api/v1/messages HTTP/1.1\r\nHost: mailpit\r\nContent-Type: application/json\r\nContent-Length: %s\r\nConnection: close\r\n\r\n%s' \"\${#BODY}\" \"\${BODY}\")\"
    rm -f /tmp/mailer-send.log"
V4_MAILER_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
printf '%s\n' "${V4_MAILER_OUTPUT_STRING}"

if grep -qx 'send_exit=0' <<<"${V4_MAILER_OUTPUT_STRING}" && grep -qx 'received=1' <<<"${V4_MAILER_OUTPUT_STRING}" \
    && grep -qx 'text_body=1' <<<"${V4_MAILER_OUTPUT_STRING}" && grep -qx 'html_body=1' <<<"${V4_MAILER_OUTPUT_STRING}"; then
    check_pass "example:welcome:resend delivered one welcome email to the relay, greeting the account in both its plain and html bodies (read out of mailpit)"
else
    check_fail "example:welcome:resend did not deliver the welcome email ($(printf '%s' "${V4_MAILER_OUTPUT_STRING}" | grep -o '^\(send_exit\|received\|text_body\|html_body\)=.*' | tr '\n' ' '))"
fi

# the message is removed with the connection held open until mailpit answers, so the removal is read, not assumed
if grep -qx 'mail_removed=200' <<<"${V4_MAILER_OUTPUT_STRING}"; then
    check_pass "the delivered message was removed from mailpit, which answered 200"
else
    check_fail "mailpit did not answer the removal of the delivered message ($(printf '%s' "${V4_MAILER_OUTPUT_STRING}" | grep -o '^mail_removed=.*'), wanted mail_removed=200)"
fi

if grep -q '^structure=.*Content-Type: multipart/alternative,Content-Type: text/plain,Content-Type: text/html,' <<<"${V4_MAILER_OUTPUT_STRING}"; then
    check_pass "the message is multipart/alternative, a plain part then an html part"
else
    check_fail "the message is not a plain and an html alternative ($(printf '%s' "${V4_MAILER_OUTPUT_STRING}" | grep -o '^structure=.*'))"
fi

check_section_end "V4 MAILER DELIVERY" "${TAG_VALIDATE}" "e2e"


# ---------------------------------------------------------------------------------------------------
# V4 EXCHANGE RATES — the outbound http client, driven through the door that needs one
# ---------------------------------------------------------------------------------------------------

check_section_start "V4 EXCHANGE RATES" "${TAG_VALIDATE}" "e2e"

# This section is the only live drive of melody/v4/httpclient: outside its own package only the v4 example
# imports it, so before this the package had compilation and its unit tests. It runs after the reset, which
# is what makes the opening quotes a known value rather than whatever a previous run left behind.
#
# The provider is a vhost of the development load balancer answering under its own name. It is not on the
# public internet on purpose — the gate has twice spent a session diagnosing external DNS — and the failure
# arms are BASES rather than targets, so pointing the application at one exercises a real failure through the
# real wiring instead of a second code path written for a test.

V4_RATE_QUOTE_STATEMENT_STRING="SELECT CONCAT(rate, '@', DATE_FORMAT(rate_as_of, '%Y-%m-%dT%H:%i:%sZ')) FROM melody_example_v4_currency WHERE id = 'cur-usd'"

V4_SEEDED_QUOTE_STRING="$(e2e_mysql_scalar "melody_example_v4" "${V4_RATE_QUOTE_STATEMENT_STRING}")"
if [[ "1.1@2026-01-01T00:00:00Z" = "${V4_SEEDED_QUOTE_STRING}" ]]; then
    check_pass "the reset left the shipped quote in place (cur-usd ${V4_SEEDED_QUOTE_STRING})"
else
    check_fail "the reset left cur-usd quoted ${V4_SEEDED_QUOTE_STRING:-<no answer>}, wanted the shipped 1.1@2026-01-01T00:00:00Z"
fi

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . example:currency:refresh-rates 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
V4_REFRESH_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
if grep -qE '2026-09-07T09:00:00Z[[:space:]]*\|[[:space:]]*1[[:space:]]*\|[[:space:]]*3[[:space:]]*\|[[:space:]]*0' <<<"${V4_REFRESH_OUTPUT_STRING}"; then
    check_pass "example:currency:refresh-rates read the provider in one attempt and wrote all three quotes"
else
    check_fail "the refresh reported ${V4_REFRESH_OUTPUT_STRING:-<empty>}, wanted the provider's instant with attempts 1, updated 3, skipped 0"
fi

# the command's word for what it wrote is not the evidence; the database is. Both halves move: the number
# and the instant, and the instant is the PROVIDER's rather than the moment the refresh happened to run.
V4_REFRESHED_QUOTE_STRING="$(e2e_mysql_scalar "melody_example_v4" "${V4_RATE_QUOTE_STATEMENT_STRING}")"
if [[ "1.0842@2026-09-07T09:00:00Z" = "${V4_REFRESHED_QUOTE_STRING}" ]]; then
    check_pass "the provider's quote landed in the catalogue (cur-usd ${V4_REFRESHED_QUOTE_STRING}, read out of band)"
else
    check_fail "cur-usd is quoted ${V4_REFRESHED_QUOTE_STRING:-<no answer>}, wanted the provider's 1.0842@2026-09-07T09:00:00Z"
fi

# the provider serves its rates to a client presenting its api key only, so the refresh above landed because the rates
# client sent RATES_API_KEY: the same document asked for without the key, or with another, is refused 401 — the control
# that the provider enforces it — and debug:parameters shows the key redacted, as the credential it is
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "wget -q -S -O /dev/null http://rates.melody.localhost.precision-soft.com/v1/latest 2>&1 | sed -n 's/^ *HTTP\/[0-9.]* \([0-9]*\).*/keyless=\1/p' | head -1
    wget -q -S -O /dev/null --header='x-api-key: not-the-key' http://rates.melody.localhost.precision-soft.com/v1/latest 2>&1 | sed -n 's/^ *HTTP\/[0-9.]* \([0-9]*\).*/wrong_key=\1/p' | head -1
    go run . debug:parameters --format json 2>/dev/null | tr -d ' \n\t' | grep -o '\"name\":\"app.rates.api_key\",\"environmentKey\":\"RATES_API_KEY\"[^}]*' | head -1 | sed 's/^/key_entry=/'"
V4_RATES_KEY_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
# the redaction is read on the entry itself, which has to exist: a renamed parameter or a crashed command leaves no
# entry, and an absent entry carries no key in clear
V4_RATES_KEY_ENTRY_STRING="$(printf '%s' "${V4_RATES_KEY_STRING}" | sed -n 's/^key_entry=//p')"
if grep -qx 'keyless=401' <<<"${V4_RATES_KEY_STRING}" && grep -qx 'wrong_key=401' <<<"${V4_RATES_KEY_STRING}" \
    && grep -q '"value":"\*\*\*\*\*\*\*\*"' <<<"${V4_RATES_KEY_ENTRY_STRING}" \
    && grep -q '"isSecret":true' <<<"${V4_RATES_KEY_ENTRY_STRING}" \
    && ! grep -q 'e2e-rates-key-0001' <<<"${V4_RATES_KEY_ENTRY_STRING}"; then
    check_pass "the provider refuses its rates without the api key the refresh sent, and debug:parameters redacts RATES_API_KEY"
else
    check_fail "the rates api key did not hold: ${V4_RATES_KEY_STRING:-<empty>}"
fi

# the reading is stored in both reference frames: the provider's stamp as it came, beside the same instant moved
# onto this application's clock. The stub answers from the balancer, whose clock is this host's, so the offset is
# measured as none and the two instants are one — the table says so in its last column.
V4_PROVIDER_STAMP_STRING="$(e2e_mysql_scalar "melody_example_v4" "SELECT DATE_FORMAT(provider_rate_as_of, '%Y-%m-%dT%H:%i:%sZ') FROM melody_example_v4_currency WHERE id = 'cur-usd'")"
if [[ "2026-09-07T09:00:00Z" = "${V4_PROVIDER_STAMP_STRING}" ]]; then
    check_pass "the provider's own stamp landed beside the quote (cur-usd provider_rate_as_of ${V4_PROVIDER_STAMP_STRING}, read out of band)"
else
    check_fail "cur-usd carries the provider stamp ${V4_PROVIDER_STAMP_STRING:-<no answer>}, wanted 2026-09-07T09:00:00Z as the document wrote it"
fi

if grep -qE '\|[[:space:]]*\+0s[[:space:]]*\|?[[:space:]]*$' <<<"${V4_REFRESH_OUTPUT_STRING}"; then
    check_pass "example:currency:refresh-rates measured the provider's clock from its answer and found no offset"
else
    check_fail "the refresh reported ${V4_REFRESH_OUTPUT_STRING:-<empty>}, wanted a measured provider clock at +0s"
fi

# the same document a second time is a provider between two moves: nothing is written and the run says
# so under its own heading, where the previous form issued a full-row UPDATE per currency and, on mysql,
# read its zero affected rows as three currencies deleted inside the run (SKIPPED 3). Columns: AS_OF,
# ATTEMPTS, UPDATED, SKIPPED, UNCHANGED, STALE, REFUSED, PROVIDER_CLOCK
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . example:currency:refresh-rates 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
V4_SECOND_REFRESH_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
if grep -qE '2026-09-07T09:00:00Z[[:space:]]*\|[[:space:]]*1[[:space:]]*\|[[:space:]]*0[[:space:]]*\|[[:space:]]*0[[:space:]]*\|[[:space:]]*3[[:space:]]*\|[[:space:]]*0[[:space:]]*\|[[:space:]]*0' <<<"${V4_SECOND_REFRESH_OUTPUT_STRING}"; then
    check_pass "a second refresh of an unmoved document reports UNCHANGED 3 and writes nothing"
else
    check_fail "the second refresh reported ${V4_SECOND_REFRESH_OUTPUT_STRING:-<empty>}, wanted updated 0, skipped 0, unchanged 3"
fi

# the export is read three ways, none of them a substring: the command's exit status, the EXPORTED and ARCHIVED
# cells of the reading's row read by column (RECORDED_AT | HEADLINE | PAYLOAD | EXPORTED | ARCHIVED), and, out of
# band, the balancer's own log holding the POST the sink answered 2xx inside the run's window
V4_EXPORT_SINCE_STRING="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "set -o pipefail; go run . catalog:report:refresh 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
V4_EXPORT_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
V4_EXPORT_STATUS_INTEGER="${RUN_IN_DEV_STATUS_INTEGER}"
V4_EXPORT_EXPORTED_STRING="$(awk -F'|' '/^[0-9]{4}-[0-9]{2}-[0-9]{2}T/ && NF >= 5 {gsub(/[[:space:]]/, "", $4); print $4; exit}' <<<"${V4_EXPORT_OUTPUT_STRING}")"
V4_EXPORT_ARCHIVED_STRING="$(awk -F'|' '/^[0-9]{4}-[0-9]{2}-[0-9]{2}T/ && NF >= 5 {gsub(/[[:space:]]/, "", $5); print $5; exit}' <<<"${V4_EXPORT_OUTPUT_STRING}")"
sleep 1
V4_EXPORT_DELIVERED_INTEGER="$(docker_compose_no_log logs --no-log-prefix --since "${V4_EXPORT_SINCE_STRING}" load-balancer 2>/dev/null | grep -c '"POST /v1/report-sink HTTP/1.1" 2' || true)"
if [[ "0" = "${V4_EXPORT_STATUS_INTEGER}" ]] && [[ "true" = "${V4_EXPORT_EXPORTED_STRING}" ]] \
    && [[ "true" = "${V4_EXPORT_ARCHIVED_STRING}" ]] && [[ 1 -le "${V4_EXPORT_DELIVERED_INTEGER:-0}" ]]; then
    check_pass "catalog:report:refresh pushed the reading to the configured sink: exit 0, EXPORTED true, ARCHIVED true, and the balancer answered the sink's POST"
else
    check_fail "the report refresh exited ${V4_EXPORT_STATUS_INTEGER:-<no status>} with EXPORTED ${V4_EXPORT_EXPORTED_STRING:-<none>}, ARCHIVED ${V4_EXPORT_ARCHIVED_STRING:-<none>} and ${V4_EXPORT_DELIVERED_INTEGER:-?} sink POST(s) answered 2xx, wanted 0, true, true and at least one (${V4_EXPORT_OUTPUT_STRING:-<empty>})"
fi

# melody resolves configuration from .env files and never from the process environment, so the two arms below
# land their base in .env.local, which overrides .env and is git-ignored. The trap and the pre-clear are the
# same hygiene the process-role section uses: a run killed before its EXIT trap would otherwise leave a base
# behind that poisons every later section.
trap restore_example_env_local_and_release_rotation EXIT
move_example_env_local_aside

write_example_env_local "RATES_BASE_URL=http://rates.melody.localhost.precision-soft.com/unavailable/\n"

# the exit code is the property, not the message: this command runs unattended on a schedule, and a provider
# it could not read has to reach an operator somehow. A zero here would leave the catalogue quoting stale
# rates with a green cron log above it.
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . example:currency:refresh-rates >/dev/null 2>&1"
V4_REFRESH_FAILURE_STATUS_INTEGER="${RUN_IN_DEV_STATUS_INTEGER}"
if [[ "0" != "${V4_REFRESH_FAILURE_STATUS_INTEGER}" ]]; then
    check_pass "a provider that refuses every attempt exits the refresh non-zero (${V4_REFRESH_FAILURE_STATUS_INTEGER})"
else
    check_fail "the refresh exited zero over a provider that answered 503 to every attempt"
fi

# the quote must not have moved: a refresh that failed has to leave the catalogue exactly as it found it
V4_QUOTE_AFTER_FAILURE_STRING="$(e2e_mysql_scalar "melody_example_v4" "${V4_RATE_QUOTE_STATEMENT_STRING}")"
if [[ "${V4_REFRESHED_QUOTE_STRING}" = "${V4_QUOTE_AFTER_FAILURE_STRING}" ]]; then
    check_pass "a failed refresh left the quote untouched (cur-usd still ${V4_QUOTE_AFTER_FAILURE_STRING})"
else
    check_fail "a failed refresh moved cur-usd from ${V4_REFRESHED_QUOTE_STRING} to ${V4_QUOTE_AFTER_FAILURE_STRING:-<no answer>}"
fi

# an absent base is how this application spells "this door is unwired", the same switch every optional
# integration carries. It is a no-op that says so and exits zero, so a deployment without a rate provider
# runs the schedule without failing it.
write_example_env_local "RATES_BASE_URL=\n"

# pipefail is set explicitly because the container runs this string through a fresh `bash -c`, which does
# NOT inherit it from this script: without it the status of a pipeline is sed's, and sed always exits zero,
# so the exit-code half of the assertion below would hold whatever the command did
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "set -o pipefail; go run . example:currency:refresh-rates 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
V4_UNCONFIGURED_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
V4_UNCONFIGURED_STATUS_INTEGER="${RUN_IN_DEV_STATUS_INTEGER}"
if [[ "0" = "${V4_UNCONFIGURED_STATUS_INTEGER}" ]] \
    && grep -q 'no rate provider is configured' <<<"${V4_UNCONFIGURED_OUTPUT_STRING}"; then
    check_pass "with no provider configured the refresh is a no-op that says so and exits zero"
else
    check_fail "an unconfigured refresh exited ${V4_UNCONFIGURED_STATUS_INTEGER:-<no status>} saying ${V4_UNCONFIGURED_OUTPUT_STRING:-<empty>}"
fi

# the export client refuses a redirect rather than following it: the sink answered from /v1/moved-sink is a 307 to the
# real sink, so a client that followed would still deliver and report success. The refusal is read on both sides —
# the command reports the export as not done and fails, and the balancer's own log, read out of band, holds the one
# POST it answered 307 and no request at all to the sink it redirected to
write_example_env_local "APP_REPORTING_EXPORT_ENDPOINT=http://rates.melody.localhost.precision-soft.com/v1/moved-sink\n"
V4_REDIRECT_SINCE_STRING="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "set -o pipefail; go run . catalog:report:refresh 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g' | grep '|'"
V4_REDIRECT_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
V4_REDIRECT_STATUS_INTEGER="${RUN_IN_DEV_STATUS_INTEGER}"
sleep 1
V4_REDIRECT_BALANCER_LOG_STRING="$(docker_compose_no_log logs --no-log-prefix --since "${V4_REDIRECT_SINCE_STRING}" load-balancer 2>/dev/null | grep -E '"POST /v1/(moved-sink|report-sink) ' || true)"
V4_REDIRECT_ANSWERED_INTEGER="$(printf '%s\n' "${V4_REDIRECT_BALANCER_LOG_STRING}" | grep -c '"POST /v1/moved-sink HTTP/1.1" 307 ' || true)"
V4_REDIRECT_FOLLOWED_INTEGER="$(printf '%s\n' "${V4_REDIRECT_BALANCER_LOG_STRING}" | grep -c '/v1/report-sink' || true)"
if [[ "0" != "${V4_REDIRECT_STATUS_INTEGER}" ]] && grep -qE '\|  false +\|' <<<"${V4_REDIRECT_OUTPUT_STRING}" \
    && [[ "1" == "${V4_REDIRECT_ANSWERED_INTEGER}" ]] && [[ "0" == "${V4_REDIRECT_FOLLOWED_INTEGER}" ]]; then
    check_pass "an export answered with a 307 is refused, not followed: the refresh fails with EXPORTED false and the balancer saw no request to the sink it redirected to"
else
    check_fail "the redirected export was not refused (status ${V4_REDIRECT_STATUS_INTEGER}, output ${V4_REDIRECT_OUTPUT_STRING:-<empty>}, balancer 307s ${V4_REDIRECT_ANSWERED_INTEGER:-?}, sink requests ${V4_REDIRECT_FOLLOWED_INTEGER:-?})"
fi

restore_example_env_local

check_section_end "V4 EXCHANGE RATES" "${TAG_VALIDATE}" "e2e"


# ---------------------------------------------------------------------------------------------------
# V4 READING ARCHIVE — the second database, on postgres, and the command family pinned to it
# ---------------------------------------------------------------------------------------------------

check_section_start "V4 READING ARCHIVE" "${TAG_VALIDATE}" "e2e"

# The v4 example holds two databases: the catalogue on mysql and the archive of catalogue readings on
# postgres. This section is the only thing that drives the v4 pgsql PROVIDER anywhere in the repository —
# the v4 library harness opens a bare pgdriver connector, and its advisory-lock section builds its locker
# over that, so before this the provider had compilation and its package tests.
#
# The out-of-band reads go through e2e_pgsql_scalar, which did not exist until this section needed it:
# until now a postgres set could only be asserted through the application's own db:<context>:status,
# which is the application's word for the state rather than the state itself.

V4_ARCHIVE_DATABASE_STRING="melody_example_v4"
V4_ARCHIVE_COUNT_STATEMENT_STRING="SELECT COUNT(*) FROM melody_example_v4_catalog_reading"

# the archive's own command family, pinned to its manager: it reaches postgres and only postgres. Run over
# a set the boot has already applied, so success here is idempotence rather than a first migration.
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . db:archive:migrate >/dev/null 2>&1; echo status=\$?"
if grep -q 'status=0' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v4 db:archive:migrate answers success over the set the archive provider already applied"
else
    check_fail "v4 db:archive:migrate failed (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

# the two families are pinned to two managers, so each names its own database. This is what a context
# buys over a second module registration, and the document each command prints is where it shows.
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . db:archive:status --format=json 2>/dev/null"
V4_ARCHIVE_STATUS_JSON_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
if grep -q '"20260907100001' <<<"${V4_ARCHIVE_STATUS_JSON_STRING}"; then
    check_pass "v4 db:archive:status names the archive's own set"
else
    check_fail "v4 db:archive:status did not name the archive set (${V4_ARCHIVE_STATUS_JSON_STRING:-<empty>})"
fi

# the catalogue family is unmoved by the archive's arrival: it still reaches mysql, and its own set is
# what it reports. A pin that had gone to the wrong manager would show here first.
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "go run . db:status --format=json 2>/dev/null"
if grep -q '"database":"melody_example_v4"' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v4 db:status still names the catalogue database, so the base family kept its manager"
else
    check_fail "v4 db:status no longer names the catalogue database (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

# what the refresh SAYS it did is not the evidence; the archive is. The count is read out of band, before
# and after, so the assertion is a difference rather than a total — the archive carries whatever earlier
# runs left, and a total would be an assertion about the order the sections happen to run in.
V4_ARCHIVE_COUNT_BEFORE_STRING="$(e2e_pgsql_scalar "${V4_ARCHIVE_DATABASE_STRING}" "${V4_ARCHIVE_COUNT_STATEMENT_STRING}")"

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "set -o pipefail; go run . catalog:report:refresh 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
V4_ARCHIVE_REFRESH_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
V4_ARCHIVE_COUNT_AFTER_STRING="$(e2e_pgsql_scalar "${V4_ARCHIVE_DATABASE_STRING}" "${V4_ARCHIVE_COUNT_STATEMENT_STRING}")"

if [[ "$(( ${V4_ARCHIVE_COUNT_BEFORE_STRING:-0} + 1 ))" = "${V4_ARCHIVE_COUNT_AFTER_STRING:-0}" ]]; then
    check_pass "catalog:report:refresh added exactly one reading to the archive (${V4_ARCHIVE_COUNT_BEFORE_STRING} -> ${V4_ARCHIVE_COUNT_AFTER_STRING})"
else
    check_fail "the refresh took the archive from ${V4_ARCHIVE_COUNT_BEFORE_STRING:-<no answer>} to ${V4_ARCHIVE_COUNT_AFTER_STRING:-<no answer>}, wanted exactly one more"
fi

if grep -qE 'ARCHIVED' <<<"${V4_ARCHIVE_REFRESH_OUTPUT_STRING}"; then
    check_pass "catalog:report:refresh reports what it did with the archive"
else
    check_fail "the refresh did not report an archive column (${V4_ARCHIVE_REFRESH_OUTPUT_STRING:-<empty>})"
fi

# the row the archive holds and the payload it carries agree on the instant, which is the property the
# truncation to the second exists for: the payload writes recorded_at as RFC3339, so a key kept finer
# would disagree with the value it keys. Asserted as an EQUALITY between the two halves of one row rather
# than against a clock, so it holds whatever second the run lands in.
V4_ARCHIVE_AGREEMENT_STRING="$(e2e_pgsql_scalar "${V4_ARCHIVE_DATABASE_STRING}" "SELECT CASE WHEN payload LIKE '%recorded_at=' || to_char(taken_at AT TIME ZONE 'UTC', 'YYYY-MM-DD\"T\"HH24:MI:SS\"Z\"') THEN 'agree' ELSE 'differ' END FROM melody_example_v4_catalog_reading ORDER BY taken_at DESC LIMIT 1")"
if [[ "agree" = "${V4_ARCHIVE_AGREEMENT_STRING}" ]]; then
    check_pass "the archived row and the payload it carries name the same instant"
else
    check_fail "the archived row and its payload disagree on the instant (${V4_ARCHIVE_AGREEMENT_STRING:-<no answer>})"
fi

# two processes running the same schedule record ONE reading between them rather than one each. That is
# the advisory lock doing the only thing it is there for, and it cannot be proved by mutation (a guard
# against a race is not), so it is driven here. The assertion is a difference of one over two runs.
V4_ARCHIVE_CONCURRENT_BEFORE_STRING="$(e2e_pgsql_scalar "${V4_ARCHIVE_DATABASE_STRING}" "${V4_ARCHIVE_COUNT_STATEMENT_STRING}")"

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "set -o pipefail; go build -o melody-example-e2e . && ( ./melody-example-e2e catalog:report:refresh >/tmp/e2e-refresh-a.out 2>&1 & ./melody-example-e2e catalog:report:refresh >/tmp/e2e-refresh-b.out 2>&1 & wait ); rm -f melody-example-e2e; sed 's/\x1b\[[0-9;]*m//g' /tmp/e2e-refresh-a.out /tmp/e2e-refresh-b.out; rm -f /tmp/e2e-refresh-a.out /tmp/e2e-refresh-b.out"
V4_ARCHIVE_CONCURRENT_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

V4_ARCHIVE_CONCURRENT_AFTER_STRING="$(e2e_pgsql_scalar "${V4_ARCHIVE_DATABASE_STRING}" "${V4_ARCHIVE_COUNT_STATEMENT_STRING}")"
V4_ARCHIVE_CONCURRENT_DELTA_INTEGER="$(( ${V4_ARCHIVE_CONCURRENT_AFTER_STRING:-0} - ${V4_ARCHIVE_CONCURRENT_BEFORE_STRING:-0} ))"
if [[ "1" = "${V4_ARCHIVE_CONCURRENT_DELTA_INTEGER}" ]]; then
    check_pass "two concurrent refreshes recorded one reading between them, not one each"
else
    check_fail "two concurrent refreshes added ${V4_ARCHIVE_CONCURRENT_DELTA_INTEGER} readings, wanted exactly 1"
fi

# the one reading is the LOCK's doing, not the second's luck: the lock is taken around the whole run, so
# the process that could not take it took no reading at all and said so — where the previous form let both
# take one and left the primary key, on the instant truncated to the second, to fold two readings into one
# only when both landed inside the same second
if grep -q 'another process is taking this reading' <<<"${V4_ARCHIVE_CONCURRENT_OUTPUT_STRING}"; then
    check_pass "the refresh that lost the archive lock skipped its run and said another process was taking the reading"
else
    check_fail "neither concurrent refresh reported a lost lock (${V4_ARCHIVE_CONCURRENT_OUTPUT_STRING:-<empty>})"
fi

# the read half. Only the anonymous arm is driven here: the authenticated flow belongs where the Go
# harness drives the listing itself, its limit and its refusals (the session snippet above serves the
# sections that have no Go twin). What this arm states is worth stating on its own: the archive carries
# the catalogue's history, so a door onto it that answered an anonymous caller would publish what the
# listings are gated for.
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "wget -q -S -O /dev/null \"\${EXAMPLE_V4_BASE_URL}/reports/api/history/\" 2>&1 | grep -m1 'HTTP/' || true"
if grep -q '401' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "an anonymous caller is refused the archive listing"
else
    check_fail "the archive listing answered ${RUN_IN_DEV_OUTPUT_STRING:-<no answer>} to an anonymous caller, wanted 401"
fi

# the listing's limit is a query value read through the bag: the first value of a repeated key is the one taken,
# and a value that is not a positive whole number is refused. The control is the same listing without a limit, which
# holds at least the two readings the refreshes above recorded, so a limit that did nothing would answer more than one
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "${EXAMPLE_SIGN_IN_SNIPPET}
    for QUERY in 'limit=1' 'limit=1&limit=5' ''; do
        COUNT=\$(wget -q -O- --header=\"\${SESSION_COOKIE_HEADER}\" --header='Accept: application/json' \"\${EXAMPLE_V4_BASE_URL}/reports/api/history/?\${QUERY}\" 2>/dev/null | grep -o '\"productCount\"' | wc -l | tr -d ' ')
        echo \"readings_\$(printf '%s' \"\${QUERY:-none}\" | tr '=&' '__')=\${COUNT}\"
    done
    wget -q -S -O /dev/null --header=\"\${SESSION_COOKIE_HEADER}\" --header='Accept: application/json' \"\${EXAMPLE_V4_BASE_URL}/reports/api/history/?limit=x\" 2>&1 | sed -n 's/^ *HTTP\/[0-9.]* \([0-9]*\).*/status_limit_x=\1/p' | head -1
${EXAMPLE_SIGN_OUT_SNIPPET}"
V4_HISTORY_LIMIT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
if grep -qx 'readings_limit_1=1' <<<"${V4_HISTORY_LIMIT_STRING}" \
    && grep -qx 'readings_limit_1_limit_5=1' <<<"${V4_HISTORY_LIMIT_STRING}" \
    && grep -qx 'status_limit_x=400' <<<"${V4_HISTORY_LIMIT_STRING}" \
    && [[ 2 -le "$(printf '%s' "${V4_HISTORY_LIMIT_STRING}" | grep -o '^readings_none=[0-9]*' | cut -d= -f2 || echo 0)" ]]; then
    check_pass "the archive listing honours ?limit=1, takes the first of a repeated limit and refuses ?limit=x with 400, where the bare listing holds more"
else
    check_fail "the archive listing's limit did not hold ($(printf '%s' "${V4_HISTORY_LIMIT_STRING}" | grep -o '^\(readings\|status\)_[a-z0-9_]*=[0-9]*' | tr '\n' ' '))"
fi

# the export answers the same readings as a csv attachment: signed in, ?limit=2 is a header and two rows, named through
# Content-Disposition, and the newest reading's headline the json listing answers is the one the csv carries first —
# the same data through the two doors
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "${EXAMPLE_SIGN_IN_SNIPPET}
    wget -q -S -O /tmp/readings-export.csv --header=\"\${SESSION_COOKIE_HEADER}\" \"\${EXAMPLE_V4_BASE_URL}/reports/api/export/?limit=2\" 2>/tmp/readings-export.headers
    sed -n 's/^ *HTTP\/[0-9.]* \([0-9]*\).*/export_status=\1/p' /tmp/readings-export.headers | head -1
    if grep -qi '^ *Content-Type: text/csv; charset=utf-8' /tmp/readings-export.headers; then echo export_csv=1; else echo export_csv=0; fi
    if grep -qiE '^ *Content-Disposition: attachment; filename=\"catalog-readings-[0-9]{4}-[0-9]{2}-[0-9]{2}\.csv\"' /tmp/readings-export.headers; then echo export_named=1; else echo export_named=0; fi
    if head -1 /tmp/readings-export.csv | grep -qx 'taken_at,headline,product_count,journal_count,payload'; then echo export_header=1; else echo export_header=0; fi
    echo \"export_rows=\$(grep -cE '^[0-9]{4}-[0-9]{2}-[0-9]{2}T' /tmp/readings-export.csv)\"
    HEADLINE=\$(wget -q -O- --header=\"\${SESSION_COOKIE_HEADER}\" --header='Accept: application/json' \"\${EXAMPLE_V4_BASE_URL}/reports/api/history/?limit=1\" 2>/dev/null | grep -o '\"headline\":\"[^\"]*\"' | head -1 | cut -d'\"' -f4)
    if [ -n \"\${HEADLINE}\" ] && sed -n '2p' /tmp/readings-export.csv | grep -qF \"\${HEADLINE}\"; then echo export_same_newest=1; else echo export_same_newest=0; fi
    rm -f /tmp/readings-export.csv /tmp/readings-export.headers
${EXAMPLE_SIGN_OUT_SNIPPET}"
V4_EXPORT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
if grep -qx 'export_status=200' <<<"${V4_EXPORT_STRING}" \
    && grep -qx 'export_csv=1' <<<"${V4_EXPORT_STRING}" \
    && grep -qx 'export_named=1' <<<"${V4_EXPORT_STRING}" \
    && grep -qx 'export_header=1' <<<"${V4_EXPORT_STRING}" \
    && grep -qx 'export_rows=2' <<<"${V4_EXPORT_STRING}" \
    && grep -qx 'export_same_newest=1' <<<"${V4_EXPORT_STRING}"; then
    check_pass "the archive export answers ?limit=2 as a named csv attachment, a header and two rows, the newest reading the json listing's"
else
    check_fail "the archive export did not hold ($(printf '%s' "${V4_EXPORT_STRING}" | grep -o '^export_[a-z_]*=[0-9]*' | tr '\n' ' '))"
fi

check_section_end "V4 READING ARCHIVE" "${TAG_VALIDATE}" "e2e"


# ---------------------------------------------------------------------------------------------------
# GRACEFUL SIGNAL SHUTDOWN — one SIGINT while serving http exits zero through NewSignalContext
# ---------------------------------------------------------------------------------------------------

check_section_start "V4 GRACEFUL SIGNAL SHUTDOWN" "${TAG_VALIDATE}" "e2e"

# melody derives the project directory from the executable location, so the binary is built into its own
# directory beside a copy of the example's .env; a .env.local there overrides the http address to a port
# the dev-supervised app does not hold (it owns 8080). Building outside the bind mount also keeps reflex
# from restarting the supervised app mid-check. Only the FIRST signal is exercised: the second-signal
# force-exit needs a hung shutdown, which the unit tests cover
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "WORK_DIRECTORY=/tmp/example-v4-signal-e2e
    rm -rf \"\${WORK_DIRECTORY}\"
    mkdir -p \"\${WORK_DIRECTORY}\"
    if ! go build -o \"\${WORK_DIRECTORY}/example-signal\" . >/tmp/example-v4-signal-build.log 2>&1; then
        echo build_failed=1
        cat /tmp/example-v4-signal-build.log
        exit 0
    fi
    cp .env \"\${WORK_DIRECTORY}/.env\"
    cp -r public \"\${WORK_DIRECTORY}/public\"
    printf 'APP_HTTP_ADDRESS=:18089\n' > \"\${WORK_DIRECTORY}/.env.local\"
    cd \"\${WORK_DIRECTORY}\" || exit 1
    ./example-signal > /tmp/example-v4-signal.log 2>&1 &
    APP_PID=\$!
    READY=0
    for _ in \$(seq 1 150); do
        if wget -q -O /dev/null http://127.0.0.1:18089/health 2>/dev/null; then
            READY=1
            break
        fi
        if ! kill -0 \${APP_PID} 2>/dev/null; then
            break
        fi
        sleep 0.2
    done
    echo \"ready=\${READY}\"
    if [ \"\${READY}\" -ne 1 ]; then
        echo '--- app log ---'
        tail -30 /tmp/example-v4-signal.log
        kill \${APP_PID} 2>/dev/null || true
        wait \${APP_PID} 2>/dev/null || true
        rm -rf \"\${WORK_DIRECTORY}\" /tmp/example-v4-signal.log /tmp/example-v4-signal-build.log
        exit 0
    fi
    if kill -0 \${APP_PID} 2>/dev/null; then
        echo alive_before_signal=1
    else
        echo alive_before_signal=0
    fi
    kill -INT \${APP_PID}
    FORCED=0
    for _ in \$(seq 1 150); do
        if ! kill -0 \${APP_PID} 2>/dev/null; then
            break
        fi
        sleep 0.2
    done
    if kill -0 \${APP_PID} 2>/dev/null; then
        FORCED=1
        kill -KILL \${APP_PID} 2>/dev/null || true
    fi
    wait \${APP_PID}
    APP_STATUS=\$?
    echo \"forced=\${FORCED}\"
    echo \"signal_exit_status=\${APP_STATUS}\"
    rm -rf \"\${WORK_DIRECTORY}\" /tmp/example-v4-signal.log /tmp/example-v4-signal-build.log"
SIGNAL_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

printf '%s\n' "${SIGNAL_OUTPUT_STRING}"

# each precondition fails distinctly: a build error or an app that never served /health means the signal
# path was never exercised, and blaming the graceful shutdown for either would point at the wrong layer
if grep -q 'build_failed=1' <<<"${SIGNAL_OUTPUT_STRING}"; then
    check_fail "the example did not build, so the signal path was not exercised"
elif ! grep -q 'ready=1' <<<"${SIGNAL_OUTPUT_STRING}"; then
    check_fail "the built example never answered /health within the readiness budget, so the signal path was not exercised"
else
    # a zero exit proves nothing if the app had already left on its own before the SIGINT was sent, so the
    # liveness probe taken right before the kill is asserted first
    if grep -q 'alive_before_signal=1' <<<"${SIGNAL_OUTPUT_STRING}"; then
        check_pass "the example was still serving when the SIGINT was sent (the exit below is attributable to the signal)"
    else
        check_fail "the example had already exited before the SIGINT was sent, so the graceful path was not exercised"
    fi

    if grep -q 'forced=0' <<<"${SIGNAL_OUTPUT_STRING}"; then
        check_pass "the example left on its own after one SIGINT (no SIGKILL was needed)"
    else
        check_fail "the example was still running 30 s after the SIGINT — the cap of this section, not the application's teardown budget — and had to be SIGKILLed"
    fi

    if grep -q 'signal_exit_status=0' <<<"${SIGNAL_OUTPUT_STRING}"; then
        check_pass "one SIGINT while serving http exited zero (the graceful path through NewSignalContext)"
    else
        check_fail "the example did not exit zero on one SIGINT ($(printf '%s' "${SIGNAL_OUTPUT_STRING}" | grep -o 'signal_exit_status=[0-9]*' || echo 'no exit status captured'))"
    fi
fi

check_section_end "V4 GRACEFUL SIGNAL SHUTDOWN" "${TAG_VALIDATE}" "e2e"


# ---------------------------------------------------------------------------------------------------
# V4 DATABASE HANDLES ON EXIT — a graceful stop closes the connections the bunorm registry opened
# ---------------------------------------------------------------------------------------------------

check_section_start "V4 DATABASE HANDLES ON EXIT" "${TAG_VALIDATE}" "e2e"

# the mysql driver names its process in every connection's attributes, so the connections one process holds are
# counted out of band by its pid, apart from every other process on the same user and host. The process is started
# detached, so the count can be read from the harness while it serves, and stopped by one SIGINT in a second call.
# The count alone cannot tell a close from a death, since the kernel closes a dead process's sockets as well; the
# server's Aborted_clients can, because it counts the clients that left without saying goodbye, and a killed process
# moves it by one where a registry that closed its pool leaves it where it was. The fourth major's example builds its
# catalogue at boot (the schema is prepared there), so the process already holds a connection before any request
V4_HANDLES_ABORTED_STATEMENT_STRING="SELECT VARIABLE_VALUE FROM performance_schema.global_status WHERE VARIABLE_NAME='Aborted_clients'"
V4_HANDLES_ABORTED_BEFORE_STRING="$(e2e_mysql_scalar "melody_example_v4" "${V4_HANDLES_ABORTED_STATEMENT_STRING}")"
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "WORK_DIRECTORY=/tmp/example-v4-handles-e2e
    rm -rf \"\${WORK_DIRECTORY}\"
    mkdir -p \"\${WORK_DIRECTORY}\"
    if ! go build -o \"\${WORK_DIRECTORY}/example-handles\" . >/tmp/example-v4-handles-build.log 2>&1; then
        echo build_failed=1
        exit 0
    fi
    cp .env \"\${WORK_DIRECTORY}/.env\"
    cp -r public \"\${WORK_DIRECTORY}/public\"
    printf 'APP_HTTP_ADDRESS=:18090\n' > \"\${WORK_DIRECTORY}/.env.local\"
    cd \"\${WORK_DIRECTORY}\" || exit 1
    setsid sh -c './example-handles >/tmp/example-v4-handles.log 2>&1 & echo \$! > example-handles.pid; wait \$!; echo \$? > example-handles.exit' >/dev/null 2>&1 &
    READY=0
    for _ in \$(seq 1 150); do
        if wget -q -O /dev/null http://127.0.0.1:18090/health 2>/dev/null; then
            READY=1
            break
        fi
        sleep 0.2
    done
    echo \"handles_ready=\${READY}\"
    echo \"handles_pid=\$(cat example-handles.pid 2>/dev/null)\""
V4_HANDLES_START_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
V4_HANDLES_PID_STRING="$(printf '%s' "${V4_HANDLES_START_STRING}" | grep -o '^handles_pid=[0-9]*' | cut -d= -f2 || true)"
V4_HANDLES_COUNT_STATEMENT_STRING="SELECT COUNT(*) FROM performance_schema.session_connect_attrs WHERE ATTR_NAME='_pid' AND ATTR_VALUE='${V4_HANDLES_PID_STRING:-none}'"
# the catalogue is opened at its first use, so a process that answered only /health holds no connection; a sign-in
# reads the directory, which opens it, and the count is read again while it serves
V4_HANDLES_IDLE_STRING="$(e2e_mysql_scalar "melody_example_v4" "${V4_HANDLES_COUNT_STATEMENT_STRING}")"
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "wget -q -O /dev/null --header='Content-Type: application/json' --post-data='{\"username\":\"handles-probe\",\"password\":\"wrong\"}' http://127.0.0.1:18090/login/check/ 2>/dev/null || true"
V4_HANDLES_SERVING_STRING="$(e2e_mysql_scalar "melody_example_v4" "${V4_HANDLES_COUNT_STATEMENT_STRING}")"

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "cd /tmp/example-v4-handles-e2e || exit 0
    kill -INT \$(cat example-handles.pid) 2>/dev/null
    for _ in \$(seq 1 150); do
        if [ -f example-handles.exit ]; then
            break
        fi
        sleep 0.2
    done
    if [ ! -f example-handles.exit ]; then
        kill -KILL \$(cat example-handles.pid) 2>/dev/null || true
    fi
    echo \"handles_exit=\$(cat example-handles.exit 2>/dev/null)\"
    cd / && rm -rf /tmp/example-v4-handles-e2e /tmp/example-v4-handles.log /tmp/example-v4-handles-build.log"
V4_HANDLES_STOP_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
V4_HANDLES_AFTER_STRING="$(e2e_mysql_scalar "melody_example_v4" "${V4_HANDLES_COUNT_STATEMENT_STRING}")"
V4_HANDLES_ABORTED_AFTER_STRING="$(e2e_mysql_scalar "melody_example_v4" "${V4_HANDLES_ABORTED_STATEMENT_STRING}")"

if grep -qx 'handles_ready=1' <<<"${V4_HANDLES_START_STRING}" && [[ -n "${V4_HANDLES_PID_STRING}" ]] \
    && [[ "${V4_HANDLES_IDLE_STRING}" =~ ^[1-9][0-9]*$ ]] \
    && [[ "${V4_HANDLES_SERVING_STRING}" =~ ^[0-9]+$ ]] && [[ 0 -lt ${V4_HANDLES_SERVING_STRING} ]] \
    && grep -qx 'handles_exit=0' <<<"${V4_HANDLES_STOP_STRING}" && [[ "0" == "${V4_HANDLES_AFTER_STRING}" ]] \
    && [[ -n "${V4_HANDLES_ABORTED_BEFORE_STRING}" ]] && [[ "${V4_HANDLES_ABORTED_BEFORE_STRING}" == "${V4_HANDLES_ABORTED_AFTER_STRING}" ]]; then
    check_pass "the catalogue built at boot held ${V4_HANDLES_IDLE_STRING} mysql connection(s) before any request, a sign-in was served over it, and a graceful stop closed the ${V4_HANDLES_SERVING_STRING} connection(s) it held, none of them aborted (read out of band by its pid and the server's Aborted_clients)"
else
    check_fail "the process did not close its connections (ready/pid ${V4_HANDLES_START_STRING:-<none>}, idle ${V4_HANDLES_IDLE_STRING:-?}, serving ${V4_HANDLES_SERVING_STRING:-?}, ${V4_HANDLES_STOP_STRING:-<no exit>}, after ${V4_HANDLES_AFTER_STRING:-?}, Aborted_clients ${V4_HANDLES_ABORTED_BEFORE_STRING:-?} -> ${V4_HANDLES_ABORTED_AFTER_STRING:-?})"
fi

check_section_end "V4 DATABASE HANDLES ON EXIT" "${TAG_VALIDATE}" "e2e"


# ---------------------------------------------------------------------------------------------------
# V4 TRACE EXPORT — spans reach the collector over OTLP, and the ones still batched are flushed on the way out
# ---------------------------------------------------------------------------------------------------

check_section_start "V4 TRACE EXPORT" "${TAG_VALIDATE}" "e2e"

# the development collector prints every span it receives, so its own log is the out-of-band read. A request carrying
# a trace context of the harness's own is found there under that trace id and the example's service name. The flush
# is read on a process of its own: its last request is answered well inside the exporter's batch interval and the
# process is stopped at once, so the span can only reach the collector if the teardown flushes the batch; the same
# arm stopped by SIGKILL, which runs no teardown, is the control, and its span never arrives
new_trace_id() {
    od -An -tx1 -N16 /dev/urandom | tr -d ' \n'
}
V4_TRACE_SERVED_STRING="$(new_trace_id)"
V4_TRACE_FLUSHED_STRING="$(new_trace_id)"
V4_TRACE_KILLED_STRING="$(new_trace_id)"
V4_TRACE_ROUTE_STRING="$(new_trace_id)"
V4_TRACE_EDGE_STRING="$(new_trace_id)"
V4_TRACE_SINCE_STRING="$(date -u +%Y-%m-%dT%H:%M:%SZ)"

run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "wget -q -O /dev/null --header='traceparent: 00-${V4_TRACE_SERVED_STRING}-00f067aa0ba902b7-01' \"\${EXAMPLE_V4_BASE_URL}/health\" 2>/dev/null
    wget -q -O /dev/null --header='Host: v4-example.melody.localhost.precision-soft.com' --header='traceparent: 00-${V4_TRACE_EDGE_STRING}-00f067aa0ba902b7-01' \"\${EXAMPLE_LOAD_BALANCER_URL}/health\" 2>/dev/null
    echo \"trace_edge_exit=\$?\"
${EXAMPLE_SIGN_IN_SNIPPET}
    wget -q -O /dev/null --header=\"\${SESSION_COOKIE_HEADER}\" --header='traceparent: 00-${V4_TRACE_ROUTE_STRING}-00f067aa0ba902b7-01' \"\${EXAMPLE_V4_BASE_URL}/ro/catalogue/\" 2>/dev/null
${EXAMPLE_SIGN_OUT_SNIPPET}
    WORK_DIRECTORY=/tmp/example-v4-trace-e2e
    rm -rf \"\${WORK_DIRECTORY}\"
    mkdir -p \"\${WORK_DIRECTORY}\"
    if ! go build -o \"\${WORK_DIRECTORY}/example-trace\" . >/tmp/example-v4-trace-build.log 2>&1; then
        echo build_failed=1
        exit 0
    fi
    cp .env \"\${WORK_DIRECTORY}/.env\"
    cp -r public \"\${WORK_DIRECTORY}/public\"
    printf 'APP_HTTP_ADDRESS=:18091\n' > \"\${WORK_DIRECTORY}/.env.local\"
    cd \"\${WORK_DIRECTORY}\" || exit 1
    for ARM in INT:${V4_TRACE_FLUSHED_STRING} KILL:${V4_TRACE_KILLED_STRING}; do
        SIGNAL=\${ARM%%:*}
        TRACE=\${ARM#*:}
        ./example-trace >/tmp/example-v4-trace.log 2>&1 &
        APP_PID=\$!
        READY=0
        for _ in \$(seq 1 150); do
            if wget -q -O /dev/null http://127.0.0.1:18091/health 2>/dev/null; then
                READY=1
                break
            fi
            sleep 0.2
        done
        echo \"trace_ready_\${SIGNAL}=\${READY}\"
        sleep 6
        wget -q -O /dev/null --header=\"traceparent: 00-\${TRACE}-00f067aa0ba902b7-01\" http://127.0.0.1:18091/health 2>/dev/null
        kill -\${SIGNAL} \${APP_PID} 2>/dev/null
        wait \${APP_PID} 2>/dev/null
        echo \"trace_exit_\${SIGNAL}=\$?\"
    done
    cd / && rm -rf \"\${WORK_DIRECTORY}\" /tmp/example-v4-trace.log /tmp/example-v4-trace-build.log"
V4_TRACE_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
printf '%s\n' "${V4_TRACE_OUTPUT_STRING}"

sleep 7
V4_TRACE_COLLECTOR_LOG_STRING="$(docker_compose_no_log --profile all logs --no-log-prefix --since "${V4_TRACE_SINCE_STRING}" otel-collector 2>/dev/null || true)"
trace_seen() {
    printf '%s' "${V4_TRACE_COLLECTOR_LOG_STRING}" | grep -c "Trace ID *: ${1}" || true
}

if [[ "1" == "$(trace_seen "${V4_TRACE_SERVED_STRING}")" ]] && grep -q 'service.name: Str(melody.example)' <<<"${V4_TRACE_COLLECTOR_LOG_STRING}"; then
    check_pass "a request carrying a trace context reached the collector as one span under that trace id, from the melody.example service"
else
    check_fail "the served request's span did not reach the collector (trace ${V4_TRACE_SERVED_STRING} seen $(trace_seen "${V4_TRACE_SERVED_STRING}") times)"
fi

# the balancer is a trusted proxy that clears the client's trace headers, so a trace a client sends through it is not
# kept, while the direct peer above, a trusted address the client does not pass through, keeps its own
if grep -qx 'trace_edge_exit=0' <<<"${V4_TRACE_OUTPUT_STRING}" && [[ "0" == "$(trace_seen "${V4_TRACE_EDGE_STRING}")" ]]; then
    check_pass "a client's trace context sent through the balancer is not kept: the balancer clears it, and the request starts a trace of its own"
else
    check_fail "a client's trace context passed the balancer ($(printf '%s' "${V4_TRACE_OUTPUT_STRING}" | grep -o '^trace_edge_exit=[0-9]*'); trace ${V4_TRACE_EDGE_STRING} seen $(trace_seen "${V4_TRACE_EDGE_STRING}") times)"
fi

if grep -qx 'trace_ready_INT=1' <<<"${V4_TRACE_OUTPUT_STRING}" && grep -qx 'trace_exit_INT=0' <<<"${V4_TRACE_OUTPUT_STRING}" \
    && grep -qx 'trace_ready_KILL=1' <<<"${V4_TRACE_OUTPUT_STRING}" && grep -qx 'trace_exit_KILL=137' <<<"${V4_TRACE_OUTPUT_STRING}" \
    && [[ "1" == "$(trace_seen "${V4_TRACE_FLUSHED_STRING}")" ]] && [[ "0" == "$(trace_seen "${V4_TRACE_KILLED_STRING}")" ]]; then
    check_pass "the span of a request answered inside the batch interval reaches the collector when SIGINT stops the process, and is lost when SIGKILL does: the teardown flushed it"
else
    check_fail "the teardown did not flush the batched span ($(printf '%s' "${V4_TRACE_OUTPUT_STRING}" | grep -o '^trace_[a-z_A-Z]*=[0-9]*' | tr '\n' ' '); flushed seen $(trace_seen "${V4_TRACE_FLUSHED_STRING}"), killed seen $(trace_seen "${V4_TRACE_KILLED_STRING}"))"
fi

# the fourth major names a server span by the route's pattern and records the pattern as http.route, never the raw
# path: a path carrying a value (a locale here, an id elsewhere) would otherwise give every value a span name of its
# own and put what the path carries into the trace store
V4_TRACE_ROUTE_SPAN_STRING="$(printf '%s\n' "${V4_TRACE_COLLECTOR_LOG_STRING}" | awk -v trace="${V4_TRACE_ROUTE_STRING}" '$0 ~ "Trace ID *: " trace { inside = 1; print; next } inside && /^Span #|^ResourceSpans|^[0-9]{4}-/ { inside = 0 } inside { print }')"
if grep -q 'Name *: GET /:_locale/catalogue$' <<<"${V4_TRACE_ROUTE_SPAN_STRING}" \
    && grep -q 'http.route: Str(/:_locale/catalogue)' <<<"${V4_TRACE_ROUTE_SPAN_STRING}" \
    && ! grep -q '/ro/catalogue' <<<"${V4_TRACE_ROUTE_SPAN_STRING}"; then
    check_pass "a request on a parameterized route reached the collector named by the route's pattern, with the pattern as http.route and the raw path nowhere in the span"
else
    check_fail "the parameterized route's span is not named by its pattern or carries the raw path ($(printf '%s' "${V4_TRACE_ROUTE_SPAN_STRING:-<no span>}" | grep 'Name\|http.route\|/ro/' | tr -s ' ' | tr '\n' ' '))"
fi

check_section_end "V4 TRACE EXPORT" "${TAG_VALIDATE}" "e2e"


# ---------------------------------------------------------------------------------------------------
# TEARDOWN BUDGET — MELODY_TEARDOWN_TIMEOUT declared in .env reaches the clean shutdown's shield
# ---------------------------------------------------------------------------------------------------

check_section_start "V4 TEARDOWN BUDGET" "${TAG_VALIDATE}" "e2e"

# the key has no consumer in the example's own .env, so only the default was ever exercised end to end and a
# change that ignored a declared value would leave every band green: this section declares the value itself,
# in the .env.local of a binary built into its own directory (the same shape as the signal section above).
# Two arms separate the declared value from the default. A budget of 1ms cannot hold the teardown, so the
# process exits 1 — the proof of the round trip, since the 10s default exits zero on a teardown that takes a
# millisecond, as the 0s arm shows. The figure itself is read back off whichever of two records the race
# between the shield's two clocks leaves: the step is handed a cooperative deadline of half the budget, and
# when the container close returns on it first the emergency record of that close carries the sub-millisecond
# budget it was cut by, while when the shield's own hard timer fires first the abandon line names the 1ms —
# measured 5 of 8 and 3 of 8 rounds on one host, and 24 of 24 abandon lines with 2 close records BESIDE them on
# another: the two faces are not exclusive, either or both may appear, and pinning one alone was a check red one
# run in three. The budget the close record carries is the cooperative deadline's remainder, which is cut to 0s
# when it has already passed and rendered in ns below a microsecond, so the record is read in all three spellings. A budget of
# 0s is the documented "no deadline": a healthy teardown exits zero under it, where a reader folding zero into
# the default would exit zero as well, which is why the 0s arm only pins that zero is admitted at boot and on
# the exit path. The port is 18092: 18081–18083 and 18094 are the Go harness's examples and 18089 the signal
# section's, and the two scripts run in sequence today, not by contract.
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "WORK_DIRECTORY=/tmp/example-v4-teardown-e2e
    rm -rf \"\${WORK_DIRECTORY}\"
    mkdir -p \"\${WORK_DIRECTORY}\"
    if ! go build -o \"\${WORK_DIRECTORY}/example-teardown\" . >/tmp/example-v4-teardown-build.log 2>&1; then
        echo build_failed=1
        cat /tmp/example-v4-teardown-build.log
        exit 0
    fi
    cp .env \"\${WORK_DIRECTORY}/.env\"
    cp -r public \"\${WORK_DIRECTORY}/public\"
    cd \"\${WORK_DIRECTORY}\" || exit 1
    for BUDGET in 1ms unlimited 0s; do
        printf 'APP_HTTP_ADDRESS=:18092\nMELODY_TEARDOWN_TIMEOUT=%s\n' \"\${BUDGET}\" > .env.local
        ./example-teardown > /tmp/example-v4-teardown-\${BUDGET}.log 2>&1 &
        APP_PID=\$!
        READY=0
        for _ in \$(seq 1 150); do
            if wget -q -O /dev/null http://127.0.0.1:18092/health 2>/dev/null; then
                READY=1
                break
            fi
            if ! kill -0 \${APP_PID} 2>/dev/null; then
                break
            fi
            sleep 0.2
        done
        echo \"ready_\${BUDGET}=\${READY}\"
        if [ \"\${READY}\" -ne 1 ]; then
            kill \${APP_PID} 2>/dev/null || true
            wait \${APP_PID}
            echo \"exit_\${BUDGET}=\$?\"
            grep 'the limit is below its minimum' /tmp/example-v4-teardown-\${BUDGET}.log | grep -c '\"environmentKey\":\"MELODY_TEARDOWN_TIMEOUT\"' | sed \"s/^/refused_by_name_\${BUDGET}=/\"
            continue
        fi
        kill -INT \${APP_PID}
        for _ in \$(seq 1 150); do
            if ! kill -0 \${APP_PID} 2>/dev/null; then
                break
            fi
            sleep 0.2
        done
        if kill -0 \${APP_PID} 2>/dev/null; then
            kill -KILL \${APP_PID} 2>/dev/null || true
        fi
        wait \${APP_PID}
        echo \"exit_\${BUDGET}=\$?\"
        grep -c 'did not return within 1ms' /tmp/example-v4-teardown-\${BUDGET}.log | sed \"s/^/abandoned_names_1ms_\${BUDGET}=/\"
        grep -c 'failed to close service container.*\"budget\":\"\([0-9.]*[µn]s\|0s\)\"' /tmp/example-v4-teardown-\${BUDGET}.log | sed \"s/^/close_cut_under_a_millisecond_\${BUDGET}=/\"
    done
    rm -rf \"\${WORK_DIRECTORY}\" /tmp/example-v4-teardown-*.log"
TEARDOWN_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

printf '%s\n' "${TEARDOWN_OUTPUT_STRING}"

if grep -q 'build_failed=1' <<<"${TEARDOWN_OUTPUT_STRING}"; then
    check_fail "the example did not build, so the teardown budget was not exercised"
elif ! grep -q 'ready_1ms=1' <<<"${TEARDOWN_OUTPUT_STRING}"; then
    check_fail "the built example never answered /health under a 1ms teardown budget, so the budget was not exercised"
else
    if grep -qx 'exit_1ms=1' <<<"${TEARDOWN_OUTPUT_STRING}"; then
        check_pass "a declared teardown budget of 1ms cuts the teardown short and the process exits 1"
    else
        check_fail "a declared teardown budget of 1ms did not turn the shutdown into an exit 1 ($(printf '%s' "${TEARDOWN_OUTPUT_STRING}" | grep -o 'exit_1ms=[0-9]*' || echo 'no exit status captured')) — the value in .env is not reaching the shield"
    fi

    if grep -qx 'abandoned_names_1ms_1ms=1' <<<"${TEARDOWN_OUTPUT_STRING}" || grep -qx 'close_cut_under_a_millisecond_1ms=1' <<<"${TEARDOWN_OUTPUT_STRING}"; then
        check_pass "the declared budget of 1ms is the figure read back on the way out: the shield's abandon line names it, or the container close's record carries the sub-millisecond deadline it was cut by"
    else
        check_fail "neither the abandon line nor the container close's record named the declared budget of 1ms ($(printf '%s' "${TEARDOWN_OUTPUT_STRING}" | grep -o 'abandoned_names_1ms_1ms=[0-9]*\|close_cut_under_a_millisecond_1ms=[0-9]*' | tr '\n' ' '))"
    fi

    # the fourth major spells the absence of a deadline unlimited, the bound grammar's word, and refuses a zero as a
    # value below the limit's minimum, naming the key
    if ! grep -q 'ready_unlimited=1' <<<"${TEARDOWN_OUTPUT_STRING}"; then
        check_fail "the built example never answered /health under an unlimited teardown budget — it must be admitted at boot as the documented no-deadline"
    elif grep -qx 'exit_unlimited=0' <<<"${TEARDOWN_OUTPUT_STRING}"; then
        check_pass "a declared teardown budget of unlimited (no deadline) is admitted at boot and a healthy teardown exits zero under it"
    else
        check_fail "a declared teardown budget of unlimited did not exit zero ($(printf '%s' "${TEARDOWN_OUTPUT_STRING}" | grep -o 'exit_unlimited=[0-9]*' || echo 'no exit status captured'))"
    fi

    if grep -qx 'ready_0s=0' <<<"${TEARDOWN_OUTPUT_STRING}" && grep -qx 'exit_0s=1' <<<"${TEARDOWN_OUTPUT_STRING}" \
        && grep -qx 'refused_by_name_0s=[1-9][0-9]*' <<<"${TEARDOWN_OUTPUT_STRING}"; then
        check_pass "a declared teardown budget of 0s is refused at boot as below the limit's minimum, naming MELODY_TEARDOWN_TIMEOUT, and the process exits 1"
    else
        check_fail "a declared teardown budget of 0s was not refused at boot by name ($(printf '%s' "${TEARDOWN_OUTPUT_STRING}" | grep -o 'ready_0s=[0-9]*\|exit_0s=[0-9]*\|refused_by_name_0s=[0-9]*' | tr '\n' ' '))"
    fi
fi

check_section_end "V4 TEARDOWN BUDGET" "${TAG_VALIDATE}" "e2e"


# ---------------------------------------------------------------------------------------------------
# HTTP SHUTDOWN TIMEOUT — MELODY_HTTP_SHUTDOWN_TIMEOUT declared in .env.local reaches the http configuration
# ---------------------------------------------------------------------------------------------------

check_section_start "V4 HTTP SHUTDOWN TIMEOUT" "${TAG_VALIDATE}" "e2e"

# the key has no consumer in the example's own .env and nothing in the example outlives a shutdown — the hub closes
# its streams when the server begins to stop — so the cut it bounds has no producer to drive: a declared 1ms with a
# connected stream exited non-zero in 1 of 8 measured rounds, a race and not a check. What is driven instead is the
# round trip of the declared value, in the .env.local of a binary built into its own directory (the shape of the
# teardown section above): zero is refused at boot by the http configuration's own message, which only a value read
# from the file can produce, and a positive value above the scope teardown is admitted and a healthy shutdown exits zero
# under it. The port is
# 18093, the next one free after the sections above.
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "WORK_DIRECTORY=/tmp/example-v4-shutdown-timeout-e2e
    rm -rf \"\${WORK_DIRECTORY}\"
    mkdir -p \"\${WORK_DIRECTORY}\"
    if ! go build -o \"\${WORK_DIRECTORY}/example-shutdown-timeout\" . >/tmp/example-v4-shutdown-timeout-build.log 2>&1; then
        echo build_failed=1
        cat /tmp/example-v4-shutdown-timeout-build.log
        exit 0
    fi
    cp .env \"\${WORK_DIRECTORY}/.env\"
    cp -r public \"\${WORK_DIRECTORY}/public\"
    cd \"\${WORK_DIRECTORY}\" || exit 1
    for BUDGET in 0s 250ms ordering; do
        case \"\${BUDGET}\" in
            250ms) printf 'APP_HTTP_ADDRESS=:18093\nMELODY_HTTP_SHUTDOWN_TIMEOUT=250ms\nMELODY_SCOPE_TEARDOWN_TIMEOUT=100ms\n' > .env.local ;;
            ordering) printf 'APP_HTTP_ADDRESS=:18093\nMELODY_HTTP_SHUTDOWN_TIMEOUT=250ms\n' > .env.local ;;
            *) printf 'APP_HTTP_ADDRESS=:18093\nMELODY_HTTP_SHUTDOWN_TIMEOUT=%s\n' \"\${BUDGET}\" > .env.local ;;
        esac
        ./example-shutdown-timeout > /tmp/example-v4-shutdown-timeout-\${BUDGET}.log 2>&1 &
        APP_PID=\$!
        READY=0
        for _ in \$(seq 1 150); do
            if wget -q -O /dev/null http://127.0.0.1:18093/health 2>/dev/null; then
                READY=1
                break
            fi
            if ! kill -0 \${APP_PID} 2>/dev/null; then
                break
            fi
            sleep 0.2
        done
        echo \"ready_\${BUDGET}=\${READY}\"
        if [ \"\${READY}\" -eq 1 ]; then
            kill -INT \${APP_PID}
            for _ in \$(seq 1 150); do
                if ! kill -0 \${APP_PID} 2>/dev/null; then
                    break
                fi
                sleep 0.2
            done
            if kill -0 \${APP_PID} 2>/dev/null; then
                kill -KILL \${APP_PID} 2>/dev/null || true
            fi
        fi
        wait \${APP_PID}
        echo \"exit_\${BUDGET}=\$?\"
        grep 'the limit is below its minimum' /tmp/example-v4-shutdown-timeout-\${BUDGET}.log | grep -c '\"environmentKey\":\"MELODY_HTTP_SHUTDOWN_TIMEOUT\"' | sed \"s/^/refused_by_name_\${BUDGET}=/\"
        grep -c 'the scope teardown timeout must stay under the http shutdown timeout' /tmp/example-v4-shutdown-timeout-\${BUDGET}.log | sed \"s/^/refused_by_ordering_\${BUDGET}=/\"
    done
    rm -rf \"\${WORK_DIRECTORY}\" /tmp/example-v4-shutdown-timeout-*.log"
SHUTDOWN_TIMEOUT_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

printf '%s\n' "${SHUTDOWN_TIMEOUT_OUTPUT_STRING}"

if grep -q 'build_failed=1' <<<"${SHUTDOWN_TIMEOUT_OUTPUT_STRING}"; then
    check_fail "the example did not build, so the http shutdown timeout was not exercised"
else
    if grep -qx 'ready_0s=0' <<<"${SHUTDOWN_TIMEOUT_OUTPUT_STRING}" \
        && grep -qx 'exit_0s=1' <<<"${SHUTDOWN_TIMEOUT_OUTPUT_STRING}" \
        && grep -qx 'refused_by_name_0s=[1-9][0-9]*' <<<"${SHUTDOWN_TIMEOUT_OUTPUT_STRING}"; then
        check_pass "a declared http shutdown timeout of 0s is refused at boot as below the limit's minimum, naming MELODY_HTTP_SHUTDOWN_TIMEOUT, and the process exits 1"
    else
        check_fail "a declared http shutdown timeout of 0s was not refused at boot by name ($(printf '%s' "${SHUTDOWN_TIMEOUT_OUTPUT_STRING}" | grep -o 'ready_0s=[0-9]*\|exit_0s=[0-9]*\|refused_by_name_0s=[0-9]*' | tr '\n' ' ')) — the value in .env.local is not reaching the http configuration"
    fi

    if grep -qx 'ready_250ms=1' <<<"${SHUTDOWN_TIMEOUT_OUTPUT_STRING}" \
        && grep -qx 'exit_250ms=0' <<<"${SHUTDOWN_TIMEOUT_OUTPUT_STRING}"; then
        check_pass "a declared http shutdown timeout of 250ms, with the scope teardown under it, is admitted at boot and a healthy shutdown exits zero under it"
    else
        check_fail "a declared http shutdown timeout of 250ms was not admitted or the shutdown did not exit zero ($(printf '%s' "${SHUTDOWN_TIMEOUT_OUTPUT_STRING}" | grep -o 'ready_250ms=[0-9]*\|exit_250ms=[0-9]*' | tr '\n' ' '))"
    fi

    # the fourth major orders the two budgets: a scope still closing when the server's own budget ran out would be cut
    # from under it, so a shutdown timeout under the default scope teardown is refused at boot by that ordering
    if grep -qx 'ready_ordering=0' <<<"${SHUTDOWN_TIMEOUT_OUTPUT_STRING}" && grep -qx 'exit_ordering=1' <<<"${SHUTDOWN_TIMEOUT_OUTPUT_STRING}" \
        && grep -qx 'refused_by_ordering_ordering=[1-9][0-9]*' <<<"${SHUTDOWN_TIMEOUT_OUTPUT_STRING}"; then
        check_pass "a declared http shutdown timeout of 250ms under the default scope teardown is refused at boot by the ordering of the two budgets"
    else
        check_fail "a shutdown timeout under the scope teardown was not refused by the ordering ($(printf '%s' "${SHUTDOWN_TIMEOUT_OUTPUT_STRING}" | grep -o 'ready_ordering=[0-9]*\|exit_ordering=[0-9]*\|refused_by_ordering_ordering=[0-9]*' | tr '\n' ' '))"
    fi
fi

check_section_end "V4 HTTP SHUTDOWN TIMEOUT" "${TAG_VALIDATE}" "e2e"

# ---------------------------------------------------------------------------------------------------
# V4 UPGRADE FROM V3 SESSION — the third major's session file read by the fourth major
# ---------------------------------------------------------------------------------------------------

check_section_start "V4 UPGRADE FROM V3 SESSION" "${TAG_VALIDATE}" "e2e"

# an upgrade keeps the session file and the database, so the session the check carries over is one the v4 binary
# opened itself, on its own database: signed in, stopped, and its data written back by the third major's own
# FileStorage, through a program built against v3/session in the workspace (GOWORK off, the module replaced by the
# checkout's v3), with no journal, which the third major never wrote. The v4 binary started again over that file must
# keep the session signed in, rewrite the file marked at construction and write one read warning naming its kind.
# The port is 18097, the next one free after the sections above.
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "WORK_DIRECTORY=/tmp/example-v4-upgrade-e2e
    WRITER_DIRECTORY=/tmp/example-v4-upgrade-e2e-writer
    rm -rf \"\${WORK_DIRECTORY}\" \"\${WRITER_DIRECTORY}\"
    mkdir -p \"\${WORK_DIRECTORY}/var/session\" \"\${WRITER_DIRECTORY}\"
    if ! go build -o \"\${WORK_DIRECTORY}/example-upgrade\" . >/tmp/example-v4-upgrade-build.log 2>&1; then
        echo build_failed=1
        cat /tmp/example-v4-upgrade-build.log
        exit 0
    fi
    V3_MODULE_DIRECTORY=\$(cd ../../v3 && pwd)
    printf 'module upgradewriter\n\ngo 1.25.0\n\nrequire github.com/precision-soft/melody/v3 v3.0.0\n\nreplace github.com/precision-soft/melody/v3 => %s\n' \"\${V3_MODULE_DIRECTORY}\" > \"\${WRITER_DIRECTORY}/go.mod\"
    cp \"\${V3_MODULE_DIRECTORY}/go.sum\" \"\${WRITER_DIRECTORY}/go.sum\"
    printf '%s\n' 'package main' '' 'import (' '    \"encoding/json\"' '    \"os\"' '    \"time\"' '' '    melodysession \"github.com/precision-soft/melody/v3/session\"' ')' '' 'func main() {' '    var data map[string]any' '    if err := json.Unmarshal([]byte(os.Args[3]), &data); nil != err {' '        panic(err)' '    }' '    storage, err := melodysession.NewFileStorageFromPath(os.Args[1])' '    if nil != err {' '        panic(err)' '    }' '    if err := storage.Save(os.Args[2], data, 24*time.Hour); nil != err {' '        panic(err)' '    }' '    if err := storage.Close(); nil != err {' '        panic(err)' '    }' '}' > \"\${WRITER_DIRECTORY}/main.go\"
    cp .env \"\${WORK_DIRECTORY}/.env\"
    cp -r public \"\${WORK_DIRECTORY}/public\"
    cd \"\${WORK_DIRECTORY}\" || exit 1
    printf 'APP_HTTP_ADDRESS=:18097\nAPP_SESSION_STORAGE=file\n' > .env.local
    wait_ready() {
        for _ in \$(seq 1 150); do
            if wget -q -O /dev/null http://127.0.0.1:18097/health 2>/dev/null; then
                echo 1
                return
            fi
            if ! kill -0 \"\$1\" 2>/dev/null; then
                break
            fi
            sleep 0.2
        done
        echo 0
    }
    stop_app() {
        kill -INT \"\$1\" 2>/dev/null || true
        for _ in \$(seq 1 150); do
            if ! kill -0 \"\$1\" 2>/dev/null; then
                break
            fi
            sleep 0.2
        done
        kill -KILL \"\$1\" 2>/dev/null || true
        wait \"\$1\" 2>/dev/null || true
    }
    ./example-upgrade > /tmp/example-v4-upgrade-first.log 2>&1 &
    APP_PID=\$!
    echo \"ready_first=\$(wait_ready \${APP_PID})\"
    COOKIE=\$(wget -q -S -O /dev/null --header='Content-Type: application/json' --header='Accept: application/json' --post-data='{\"username\":\"editor\",\"password\":\"editor\"}' http://127.0.0.1:18097/login/check/ 2>&1 | sed -n 's/^ *Set-Cookie: *\([^;]*\).*/\1/p' | head -1)
    SESSION_ID=\${COOKIE#*=}
    stop_app \${APP_PID}
    # the close compacts the journal into the snapshot, so the session is read there, its data object holding no other
    SESSION_DATA=\$(sed -n \"s/.*\\\"\${SESSION_ID}\\\":{\\\"data\\\":\\({[^}]*}\\).*/\\1/p\" var/session/session.json 2>/dev/null)
    echo \"session_carried=\$([ -n \"\${SESSION_ID}\" ] && [ -n \"\${SESSION_DATA}\" ] && echo 1 || echo 0)\"
    rm -f var/session/session.json var/session/session.json.journal
    if (cd \"\${WRITER_DIRECTORY}\" && GOWORK=off GOFLAGS=-mod=mod go run . \"\${WORK_DIRECTORY}/var/session/session.json\" \"\${SESSION_ID}\" \"\${SESSION_DATA}\") >/tmp/example-v4-upgrade-writer.log 2>&1; then
        echo written_by_v3=\$([ ! -e var/session/session.json.journal ] && grep -qF \"\${SESSION_ID}\" var/session/session.json && ! head -c 12 var/session/session.json | grep -qF '_melody' && echo 1 || echo 0)
    else
        echo written_by_v3=0
        cat /tmp/example-v4-upgrade-writer.log
    fi
    ./example-upgrade > /tmp/example-v4-upgrade-second.log 2>&1 &
    APP_PID=\$!
    echo \"ready_second=\$(wait_ready \${APP_PID})\"
    echo \"marked=\$(head -c 30 var/session/session.json | grep -c '^{\"_melody\":4,\"sessions\":{')\"
    echo \"carried_status=\$(wget -q -S -O /dev/null --header=\"Cookie: \${COOKIE}\" --header='Accept: application/json' http://127.0.0.1:18097/outbox/status 2>&1 | sed -n 's/^ *HTTP\/[0-9.]* \([0-9]*\).*/\1/p' | tail -1)\"
    echo \"anonymous_status=\$(wget -q -S -O /dev/null --header='Accept: application/json' http://127.0.0.1:18097/outbox/status 2>&1 | sed -n 's/^ *HTTP\/[0-9.]* \([0-9]*\).*/\1/p' | tail -1)\"
    stop_app \${APP_PID}
    echo \"read_warnings=\$(cat var/log/*.log /tmp/example-v4-upgrade-second.log 2>/dev/null | grep \"a payload in the third major's format was read and translated\" | grep -c '\"kind\":\"session.snapshot\"')\"
    rm -rf \"\${WORK_DIRECTORY}\" \"\${WRITER_DIRECTORY}\" /tmp/example-v4-upgrade-*.log"
UPGRADE_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

printf '%s\n' "${UPGRADE_OUTPUT_STRING}"

if grep -q 'build_failed=1' <<<"${UPGRADE_OUTPUT_STRING}"; then
    check_fail "the example did not build, so the upgrade from a third-major session file was not exercised"
else
    if grep -qx 'ready_first=1' <<<"${UPGRADE_OUTPUT_STRING}" && grep -qx 'session_carried=1' <<<"${UPGRADE_OUTPUT_STRING}" \
        && grep -qx 'written_by_v3=1' <<<"${UPGRADE_OUTPUT_STRING}" && grep -qx 'ready_second=1' <<<"${UPGRADE_OUTPUT_STRING}"; then
        check_pass "a session the v4 binary opened was written back by the third major's FileStorage, unmarked and without a journal, and the v4 binary boots over that file"
    else
        check_fail "the third-major session file was not produced or the v4 binary did not boot over it ($(printf '%s' "${UPGRADE_OUTPUT_STRING}" | grep -o 'ready_first=[0-9]*\|session_carried=[0-9]*\|written_by_v3=[0-9]*\|ready_second=[0-9]*' | tr '\n' ' '))"
    fi

    if grep -qx 'carried_status=200' <<<"${UPGRADE_OUTPUT_STRING}" && grep -qx 'anonymous_status=401' <<<"${UPGRADE_OUTPUT_STRING}"; then
        check_pass "the session carried in the third major's file stays signed in on the fourth major (200), where a request without it answers 401"
    else
        check_fail "the session carried in the third major's file did not stay signed in ($(printf '%s' "${UPGRADE_OUTPUT_STRING}" | grep -o 'carried_status=[0-9]*\|anonymous_status=[0-9]*' | tr '\n' ' '))"
    fi

    if grep -qx 'marked=1' <<<"${UPGRADE_OUTPUT_STRING}"; then
        check_pass "the third major's session file is rewritten marked with the format version at construction, before any request"
    else
        check_fail "the third major's session file was not rewritten marked at construction ($(printf '%s' "${UPGRADE_OUTPUT_STRING}" | grep -o 'marked=[0-9]*'))"
    fi

    if grep -qx 'read_warnings=1' <<<"${UPGRADE_OUTPUT_STRING}"; then
        check_pass "the read of the third major's session file writes one read warning naming the session snapshot kind"
    else
        check_fail "the read of the third major's session file did not write exactly one read warning ($(printf '%s' "${UPGRADE_OUTPUT_STRING}" | grep -o 'read_warnings=[0-9]*'))"
    fi
fi

check_section_end "V4 UPGRADE FROM V3 SESSION" "${TAG_VALIDATE}" "e2e"

# ---------------------------------------------------------------------------------------------------
# V4 JOURNAL ROTATION — eight console processes sharing one journal rotate it past a 1 MiB cap and lose no record
# ---------------------------------------------------------------------------------------------------

check_section_start "V4 JOURNAL ROTATION" "${TAG_VALIDATE}" "e2e"

# one binary in its own directory beside a copy of the example's .env, so the supervised journal is never touched. Eight
# loops run app:info at once against one journal capped at 1 MiB, every generation kept and the ones from the second up
# gzipped, until a second generation exists. Every run writes one "starting cli application" record, so the journal and
# its generations hold the runs the loops count, each exactly once; a line that is not one whole record is a record
# split across two generations, and a missing record a lost generation.
run_in_dev_capture "${V4_EXAMPLE_DIRECTORY_STRING}" "WORK_DIRECTORY=/tmp/example-v4-rotation-e2e
    rm -rf \"\${WORK_DIRECTORY}\"
    mkdir -p \"\${WORK_DIRECTORY}\"
    if ! go build -o \"\${WORK_DIRECTORY}/example-rotation\" . >/tmp/example-v4-rotation-build.log 2>&1; then
        echo build_failed=1
        cat /tmp/example-v4-rotation-build.log
        exit 0
    fi
    cp .env \"\${WORK_DIRECTORY}/.env\"
    cp -r public \"\${WORK_DIRECTORY}/public\"
    cd \"\${WORK_DIRECTORY}\" || exit 1
    printf 'MELODY_LOG_ROTATE_MAX_BYTES=1048576\nMELODY_LOG_ROTATE_MAX_AGE=unlimited\nMELODY_LOG_ROTATE_MAX_GENERATIONS=unlimited\nMELODY_LOG_ROTATE_COMPRESS=true\n' > .env.local
    run_loop() {
        RUNS=0
        while [ \"\${RUNS}\" -lt 600 ] && [ ! -e var/log/dev.log.2 ] && [ ! -e var/log/dev.log.2.gz ]; do
            ./example-rotation app:info >/dev/null 2>&1 || echo \"run_failed=\$?\"
            RUNS=\$((RUNS + 1))
        done
        echo \"\${RUNS}\" > \"runs.\$1\"
    }
    for LOOP in 1 2 3 4 5 6 7 8; do
        run_loop \"\${LOOP}\" &
    done
    wait
    generation() {
        if [ 0 -eq \"\$1\" ]; then
            cat var/log/dev.log
        elif [ -f \"var/log/dev.log.\$1\" ]; then
            cat \"var/log/dev.log.\$1\"
        else
            gzip -dc \"var/log/dev.log.\$1.gz\"
        fi
    }
    GENERATIONS=0
    while [ -f \"var/log/dev.log.\$((GENERATIONS + 1))\" ] || [ -f \"var/log/dev.log.\$((GENERATIONS + 1)).gz\" ]; do
        GENERATIONS=\$((GENERATIONS + 1))
    done
    echo \"generations=\${GENERATIONS}\"
    if [ -e \"var/log/dev.log.\$((GENERATIONS + 2))\" ] || [ -e \"var/log/dev.log.\$((GENERATIONS + 2)).gz\" ]; then echo generation_gap=1; else echo generation_gap=0; fi
    if [ -f var/log/dev.log.1 ]; then echo first_plain=1; else echo first_plain=0; fi
    echo \"compressed=\$(ls var/log/dev.log.*.gz 2>/dev/null | wc -l)\"
    SPLIT=0
    STARTS=0
    for N in \$(seq 0 \"\${GENERATIONS}\"); do
        SPLIT=\$((SPLIT + \$(generation \"\${N}\" | grep -cv '^{.*}\$')))
        STARTS=\$((STARTS + \$(generation \"\${N}\" | grep -c '\"message\":\"starting cli application\"')))
    done
    echo \"split_lines=\${SPLIT}\"
    echo \"start_records=\${STARTS}\"
    echo \"runs=\$(cat runs.* | awk '{ total += \$1 } END { print total }')\""
ROTATION_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

ROTATION_RUNS_STRING="$(grep -o '^runs=[0-9]*' <<<"${ROTATION_OUTPUT_STRING}" | cut -d= -f2)"
ROTATION_GENERATIONS_STRING="$(grep -o '^generations=[0-9]*' <<<"${ROTATION_OUTPUT_STRING}" | cut -d= -f2)"

if grep -qx 'generation_gap=0' <<<"${ROTATION_OUTPUT_STRING}" && grep -qx 'split_lines=0' <<<"${ROTATION_OUTPUT_STRING}" && grep -qx 'first_plain=1' <<<"${ROTATION_OUTPUT_STRING}" && [[ 2 -le "${ROTATION_GENERATIONS_STRING:-0}" ]] && ! grep -qx 'compressed=0' <<<"${ROTATION_OUTPUT_STRING}"; then
    check_pass "eight processes sharing one journal capped at 1 MiB rotate it into ${ROTATION_GENERATIONS_STRING} numbered generations, every line one whole record, the first plain and the older gzipped"
else
    check_fail "the shared journal did not rotate into whole, numbered generations ($(printf '%s' "${ROTATION_OUTPUT_STRING}" | grep -o 'build_failed=1\|generations=[0-9]*\|generation_gap=[0-9]*\|first_plain=[0-9]*\|compressed=[0-9]*\|split_lines=[0-9]*' | tr '\n' ' '))"
fi

if [[ "" != "${ROTATION_RUNS_STRING}" ]] && grep -qx "start_records=${ROTATION_RUNS_STRING}" <<<"${ROTATION_OUTPUT_STRING}" && ! grep -q '^run_failed=' <<<"${ROTATION_OUTPUT_STRING}"; then
    check_pass "each of the ${ROTATION_RUNS_STRING} runs left its start record in exactly one generation"
else
    check_fail "the generations do not hold one start record per run ($(printf '%s' "${ROTATION_OUTPUT_STRING}" | grep -o 'runs=[0-9]*\|start_records=[0-9]*\|run_failed=[0-9]*' | sort | uniq -c | tr '\n' ' '))"
fi

check_section_end "V4 JOURNAL ROTATION" "${TAG_VALIDATE}" "e2e"

# ---------------------------------------------------------------------------------------------------

e2e_release_v4_journal_rotation

finish_checks "stack v4" "${EXPECTED_CHECK_COUNT_INTEGER}"
