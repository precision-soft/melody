#!/usr/bin/env bash

set -euo pipefail
IFS=$'\n\t'

SCRIPT_DIRECTORY_STRING="$(cd -P "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

. "${SCRIPT_DIRECTORY_STRING}/common.sh"

acquire_validation_lock

e2e_require_dev_service

EXPECTED_CHECK_COUNT_INTEGER=195
readonly EXPECTED_CHECK_COUNT_INTEGER

info "stack checks drive the v3 example application: ${EXAMPLE_DIRECTORY_STRING}"
info "v3-only module: wiring generate, openapi generate, outbox relay, encrypt bulk"
info "v3-only through the example app: exclusive/grant demo commands, command-owned --role, app:info process_role, product:list --limit, cron configuration, optional-env-key parameter"
info "the v3 example registers the bunorm/migrate family over its own one-migration schema (V3 DATABASE MIGRATIONS)"
info "per-major coverage (boot, login/session, traversal, 404, cli, SIGINT) runs in .dev/e2e/run.sh for majors: ${MELODY_E2E_MAJORS:-<none>}"

check_section_start "EXCLUSIVE COMMAND ACROSS TWO INSTANCES" "${TAG_VALIDATE}" "e2e"

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "rm -f /tmp/exclusive-first.log /tmp/exclusive-second.log
    go run . example:exclusive:tick --hold 12s > /tmp/exclusive-first.log 2>&1 &
    FIRST_PID=\$!
    HOLDER_MARKER_SEEN=0
    for _ in \$(seq 1 900); do
        if grep -q 'exclusive tick: started' /tmp/exclusive-first.log 2>/dev/null; then
            HOLDER_MARKER_SEEN=1
            break
        fi
        sleep 0.2
    done
    if [ \"\${HOLDER_MARKER_SEEN}\" -ne 1 ]; then
        echo 'holder_marker_timeout=1'
        echo '--- first ---'
        cat /tmp/exclusive-first.log
        kill \${FIRST_PID} 2>/dev/null || true
        wait \${FIRST_PID} 2>/dev/null || true
        exit 0
    fi
    go run . example:exclusive:tick --hold 1s > /tmp/exclusive-second.log 2>&1
    SECOND_STATUS=\$?
    wait \${FIRST_PID}
    FIRST_STATUS=\$?
    echo \"first_status=\${FIRST_STATUS}\"
    echo \"second_status=\${SECOND_STATUS}\"
    echo \"first_started=\$(grep -c 'exclusive tick: started' /tmp/exclusive-first.log 2>/dev/null || true)\"
    echo \"second_started=\$(grep -c 'exclusive tick: started' /tmp/exclusive-second.log 2>/dev/null || true)\"
    echo '--- first ---'
    cat /tmp/exclusive-first.log
    echo '--- second ---'
    cat /tmp/exclusive-second.log"
EXCLUSIVE_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

printf '%s\n' "${EXCLUSIVE_OUTPUT_STRING}"

if grep -q 'holder_marker_timeout=1' <<<"${EXCLUSIVE_OUTPUT_STRING}"; then
    check_fail "the holder never printed the start marker within the wait budget (cold build cache still compiling?) — mutual exclusion was not exercised, this is not a lock failure"
    check_section_end "EXCLUSIVE COMMAND ACROSS TWO INSTANCES" "${TAG_VALIDATE}" "e2e"
else

STARTED_COUNT_INTEGER="$(printf '%s' "${EXCLUSIVE_OUTPUT_STRING}" | grep -c 'exclusive tick: started' || true)"

if [[ "1" = "${STARTED_COUNT_INTEGER}" ]]; then
    check_pass "exactly one of two concurrent instances ran the command body"
else
    check_fail "expected exactly one instance to run the body, ${STARTED_COUNT_INTEGER} did"
fi

if grep -q 'second_status=0' <<<"${EXCLUSIVE_OUTPUT_STRING}"; then
    check_pass "the instance that lost the lock exited zero (a cron fleet stays green)"
else
    check_fail "the instance that lost the lock did not exit zero"
fi

if grep -q 'first_status=0' <<<"${EXCLUSIVE_OUTPUT_STRING}"; then
    check_pass "the instance that held the lock exited zero"
else
    check_fail "the instance that held the lock did not exit zero"
fi

if grep -q 'first_started=1' <<<"${EXCLUSIVE_OUTPUT_STRING}"; then
    check_pass "the holder is the instance that ran the body"
else
    check_fail "the holder never entered the command body, so exclusivity was never exercised"
fi

if grep -q 'second_started=0' <<<"${EXCLUSIVE_OUTPUT_STRING}"; then
    check_pass "the contender was turned away while the holder was inside the body"
else
    check_fail "the contender entered the command body while the holder held the lock"
fi

check_section_end "EXCLUSIVE COMMAND ACROSS TWO INSTANCES" "${TAG_VALIDATE}" "e2e"

fi

check_section_start "PROCESS ROLE RESOLUTION" "${TAG_VALIDATE}" "e2e"

EXAMPLE_ENV_LOCAL_MARKER_STRING="# written by the e2e process-role check"

EXAMPLE_ENV_LOCAL_STALE_BACKUP_STATUS_INTEGER=3

backup_example_env_local() {
    docker_compose_no_log exec -T "${E2E_SERVICE_NAME_STRING}" bash -c "if [ -e '${EXAMPLE_ENV_LOCAL_PATH_STRING}' ]; then if [ -e '${EXAMPLE_ENV_LOCAL_PATH_STRING}.e2e-backup' ]; then exit ${EXAMPLE_ENV_LOCAL_STALE_BACKUP_STATUS_INTEGER}; fi; mv '${EXAMPLE_ENV_LOCAL_PATH_STRING}' '${EXAMPLE_ENV_LOCAL_PATH_STRING}.e2e-backup'; fi" </dev/null
}

restore_example_env_local() {
    docker_compose_no_log exec -T "${E2E_SERVICE_NAME_STRING}" bash -c "if [ -e '${EXAMPLE_ENV_LOCAL_PATH_STRING}' ] && [ '${EXAMPLE_ENV_LOCAL_MARKER_STRING}' = \"\$(head -n 1 '${EXAMPLE_ENV_LOCAL_PATH_STRING}')\" ]; then rm -f '${EXAMPLE_ENV_LOCAL_PATH_STRING}'; fi; if [ -e '${EXAMPLE_ENV_LOCAL_PATH_STRING}.e2e-backup' ] && [ ! -e '${EXAMPLE_ENV_LOCAL_PATH_STRING}' ]; then mv '${EXAMPLE_ENV_LOCAL_PATH_STRING}.e2e-backup' '${EXAMPLE_ENV_LOCAL_PATH_STRING}'; fi" </dev/null || true
}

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

trap restore_example_env_local EXIT

move_example_env_local_aside

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . app:info 2>/dev/null | grep '^process_role:'"
DEFAULT_ROLE_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
if [[ "${DEFAULT_ROLE_STRING}" = *"all"* ]]; then
    check_pass "the default process role is 'all' (${DEFAULT_ROLE_STRING})"
else
    check_fail "the default process role was ${DEFAULT_ROLE_STRING:-<empty>}, wanted 'all'"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . --role worker app:info 2>/dev/null | grep '^process_role:'"
FLAG_ROLE_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
if [[ "${FLAG_ROLE_STRING}" = *"worker"* ]]; then
    check_pass "--role worker selects the worker role (${FLAG_ROLE_STRING})"
else
    check_fail "--role worker produced ${FLAG_ROLE_STRING:-<empty>}, wanted 'worker'"
fi

docker_compose_no_log exec -T "${E2E_SERVICE_NAME_STRING}" \
    bash -c "printf '%s\nMELODY_PROCESS_ROLE=web\n' '${EXAMPLE_ENV_LOCAL_MARKER_STRING}' > ${EXAMPLE_ENV_LOCAL_PATH_STRING}" </dev/null

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . app:info 2>/dev/null | grep '^process_role:'"
ENV_ROLE_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
if [[ "${ENV_ROLE_STRING}" = *"web"* ]]; then
    check_pass "MELODY_PROCESS_ROLE from .env selects the web role (${ENV_ROLE_STRING})"
else
    check_fail "MELODY_PROCESS_ROLE=web produced ${ENV_ROLE_STRING:-<empty>}, wanted 'web'"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . --role worker app:info 2>/dev/null | grep '^process_role:'"
PRECEDENCE_ROLE_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
if [[ "${PRECEDENCE_ROLE_STRING}" = *"worker"* ]]; then
    check_pass "an explicit --role beats MELODY_PROCESS_ROLE (${PRECEDENCE_ROLE_STRING})"
else
    check_fail "--role worker over MELODY_PROCESS_ROLE=web produced ${PRECEDENCE_ROLE_STRING:-<empty>}, wanted 'worker'"
fi

restore_example_env_local
trap - EXIT

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . --role nonsense app:info >/tmp/role-reject.log 2>&1; echo \"role_exit_status=\$?\"; grep -c 'invalid role' /tmp/role-reject.log 2>/dev/null | sed 's/^/role_diagnostic_count=/' || true"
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

check_section_end "PROCESS ROLE RESOLUTION" "${TAG_VALIDATE}" "e2e"

check_section_start "CRON CRONTAB-NO-USER TEMPLATE" "${TAG_VALIDATE}" "e2e"

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "rm -f /tmp/crontab-with-user; go run . melody:cron:generate --out /tmp/crontab-with-user >/dev/null 2>&1; cat /tmp/crontab-with-user 2>/dev/null"
CRONTAB_WITH_USER_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "rm -f /tmp/crontab-no-user; go run . melody:cron:generate --template crontab-no-user --out /tmp/crontab-no-user >/dev/null 2>&1; cat /tmp/crontab-no-user 2>/dev/null"
CRONTAB_NO_USER_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

if [[ "" = "${CRONTAB_NO_USER_STRING}" ]]; then
    check_fail "the crontab-no-user template produced no output"
else
    printf '%s\n' "${CRONTAB_NO_USER_STRING}"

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

    if grep -qF '# owned by melody:cron:generate' <<<"${CRONTAB_WITH_USER_STRING}"; then
        check_pass "the generated crontab carries the ownership marker"
    else
        check_fail "the generated crontab does not carry the ownership marker"
    fi

    if grep -q 'product:list --limit=2' <<<"${CRONTAB_WITH_USER_STRING}"; then
        check_pass "EntryConfig.Arguments reach the generated crontab line (product:list --limit=2)"
    else
        check_fail "EntryConfig.Arguments did not reach the generated crontab line"
    fi
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "rm -rf /tmp/cron-prune-band && mkdir -p /tmp/cron-prune-band; go run . melody:cron:generate --out /tmp/cron-prune-band/stale.crontab >/dev/null 2>&1; printf '# written by the operator\n*/5 * * * * root /usr/local/bin/backup\n' > /tmp/cron-prune-band/operator.crontab; go run . melody:cron:generate --out /tmp/cron-prune-band/crontab --prune >/dev/null 2>&1; cat /tmp/cron-prune-band/stale.crontab 2>/dev/null"
PRUNED_STALE_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

if grep -qF '# owned by melody:cron:generate' <<<"${PRUNED_STALE_STRING}" && ! grep -q 'product:list' <<<"${PRUNED_STALE_STRING}"; then
    check_pass "--prune emptied the stale destination down to its marker-carrying header"
else
    check_fail "--prune left the stale destination running or destroyed its marker"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "cat /tmp/cron-prune-band/operator.crontab 2>/dev/null"
OPERATOR_FILE_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

if grep -q '/usr/local/bin/backup' <<<"${OPERATOR_FILE_STRING}"; then
    check_pass "--prune left the operator's unowned file untouched"
else
    check_fail "--prune touched a file it cannot prove it wrote"
fi

if grep -qxF '# owned by melody:cron:generate for melody-example' <<<"${CRONTAB_WITH_USER_STRING}"; then
    check_pass "the generated crontab's ownership line names the application (melody-example)"
else
    check_fail "the generated crontab's ownership line does not name the application"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "WORK_DIRECTORY=/tmp/example-neighbour-e2e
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

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "rm -f /tmp/cron-band-k8s.yaml; go run . melody:cron:generate --template k8s --image registry.example/app:1 --out /tmp/cron-band-k8s.yaml >/dev/null 2>&1; cat /tmp/cron-band-k8s.yaml 2>/dev/null"
K8S_MANIFEST_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

if grep -qxF '# owned by melody:cron:generate for melody-example' <<<"${K8S_MANIFEST_STRING}" && grep -q 'apiVersion: batch/v1' <<<"${K8S_MANIFEST_STRING}"; then
    check_pass "the k8s manifests carry the application's ownership line beside their CronJob documents"
else
    check_fail "the k8s manifests do not carry the application's ownership line (or rendered no CronJob)"
fi

check_section_end "CRON CRONTAB-NO-USER TEMPLATE" "${TAG_VALIDATE}" "e2e"

check_section_start "V3 CRON GENERATE" "${TAG_VALIDATE}" "e2e"

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "WORK_DIRECTORY=/tmp/example-cron-generate-e2e
    rm -rf \"\${WORK_DIRECTORY}\"
    mkdir -p \"\${WORK_DIRECTORY}\"
    if ! go build -o \"\${WORK_DIRECTORY}/example-cron\" . >/tmp/example-cron-build.log 2>&1; then
        echo build_failed=1
        exit 0
    fi
    cp .env \"\${WORK_DIRECTORY}/.env\"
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
V3_CRON_GENERATE_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
printf '%s\n' "${V3_CRON_GENERATE_OUTPUT_STRING}"

cron_generate_has() {
    grep -qx "${1}" <<<"${V3_CRON_GENERATE_OUTPUT_STRING}"
}

cron_generate_value() {
    printf '%s' "${V3_CRON_GENERATE_OUTPUT_STRING}" | grep -o "^${1}=.*" | head -1 || true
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

check_section_end "V3 CRON GENERATE" "${TAG_VALIDATE}" "e2e"

check_section_start "CRON IN-PROCESS RUNNER" "${TAG_VALIDATE}" "e2e"

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "BEFORE_COUNT=\$(grep -c 'cron runner ignores EntryConfig.User' var/log/dev.log 2>/dev/null || true); go run . melody:cron:run --once >/dev/null 2>&1; echo status=\$?; AFTER_COUNT=\$(grep -c 'cron runner ignores EntryConfig.User' var/log/dev.log 2>/dev/null || true); echo \"user_warning_before=\${BEFORE_COUNT:-0}\"; echo \"user_warning_after=\${AFTER_COUNT:-0}\""
RUNNER_ONCE_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

if grep -q 'status=0' <<<"${RUNNER_ONCE_STRING}"; then
    check_pass "melody:cron:run --once evaluated the schedule in-process and exited cleanly"
else
    check_fail "melody:cron:run --once did not exit cleanly (${RUNNER_ONCE_STRING:-<empty>})"
fi

RUNNER_WARNING_BEFORE_INTEGER="$(printf '%s' "${RUNNER_ONCE_STRING}" | grep -o 'user_warning_before=[0-9]*' | head -1 | cut -d= -f2 || true)"
RUNNER_WARNING_AFTER_INTEGER="$(printf '%s' "${RUNNER_ONCE_STRING}" | grep -o 'user_warning_after=[0-9]*' | head -1 | cut -d= -f2 || true)"

if [[ "${RUNNER_WARNING_AFTER_INTEGER:-0}" -gt "${RUNNER_WARNING_BEFORE_INTEGER:-0}" ]]; then
    check_pass "the runner resolved the shared Configuration (it reported the user-carrying product:list entry, ${RUNNER_WARNING_BEFORE_INTEGER:-0} -> ${RUNNER_WARNING_AFTER_INTEGER:-0})"
else
    check_fail "the runner did not report the user-carrying entry (${RUNNER_WARNING_BEFORE_INTEGER:-0} -> ${RUNNER_WARNING_AFTER_INTEGER:-0}), so nothing proves it parsed the Configuration"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . melody:cron:run --once --format=json 2>/dev/null"
RUNNER_JSON_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | tr -d ' \n\t')"

if grep -q '"configured":4' <<<"${RUNNER_JSON_STRING}"; then
    check_pass "the v3 runner's json envelope counts the four configured entries"
else
    check_fail "the v3 runner's json envelope does not count the four configured entries: ${RUNNER_JSON_STRING:-<empty>}"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . melody:cron:run --once --format=json 2>/dev/null | tail -1 >/tmp/cron-once.json
    tr -d ' \n\t' </tmp/cron-once.json | grep -o '\"at\":\"[^\"]*\"' | head -1 | sed 's/^/at=/'
    RUN_ID=\$(tr -d ' \n\t' </tmp/cron-once.json | grep -o '{\"command\":\"app:info\",\"schedule\":\"\*\*\*\*\*\",\"arguments\":\[\],\"runId\":\"[0-9a-f-]*\",\"durationMilliseconds\":[0-9]*,\"failed\":false' | grep -o '\"runId\":\"[0-9a-f-]*\"' | cut -d'\"' -f4)
    echo \"heartbeat_run=\${RUN_ID:-none}\"
    echo \"journaled=\$(grep '\"message\":\"cron: scheduled command output\"' var/log/dev.log | grep -c \"\${RUN_ID:-none}\")\"
    rm -f /tmp/cron-once.json"
V3_CRON_HEARTBEAT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
if grep -qE '^at="at":"[0-9T:-]+\+0[23]:00"$' <<<"${V3_CRON_HEARTBEAT_STRING}" \
    && grep -qE '^heartbeat_run=[0-9a-f]{8}-' <<<"${V3_CRON_HEARTBEAT_STRING}" \
    && grep -qx 'journaled=1' <<<"${V3_CRON_HEARTBEAT_STRING}"; then
    check_pass "the once-run dispatched the minute heartbeat app:info, journaled under its run id, on a minute stamped in Bucharest"
else
    check_fail "the minute heartbeat did not hold: ${V3_CRON_HEARTBEAT_STRING:-<empty>}"
fi

check_section_end "CRON IN-PROCESS RUNNER" "${TAG_VALIDATE}" "e2e"

check_section_start "COMMAND-OWNED ROLE FLAG" "${TAG_VALIDATE}" "e2e"

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . example:grant:role --role 'ROLE_X,ADMIN' ada 2>&1 | sed 's/\x1b\[[0-9;]*m//g'"
GRANT_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

if grep -q 'role "ROLE_X,ADMIN" must not contain commas' <<<"${GRANT_OUTPUT_STRING}"; then
    check_pass "a command's own --role after the command name reaches the command (not the runtime role parser)"
else
    check_fail "the command-owned --role flag did not reach the command (${GRANT_OUTPUT_STRING:-<empty>})"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . example:grant:role --role ROLE_ADMIM ada 2>&1 | sed 's/\x1b\[[0-9;]*m//g'"
MISSPELT_GRANT_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

if grep -q 'role "ROLE_ADMIM" is not one this application knows (ROLE_USER, ROLE_EDITOR, ROLE_ADMIN)' <<<"${MISSPELT_GRANT_OUTPUT_STRING}"; then
    check_pass "a role outside the application's vocabulary is refused by name, with the vocabulary"
else
    check_fail "a misspelt role was not refused (${MISSPELT_GRANT_OUTPUT_STRING:-<empty>})"
fi

check_section_end "COMMAND-OWNED ROLE FLAG" "${TAG_VALIDATE}" "e2e"

check_section_start "LAZY SERVICE RESOLUTION" "${TAG_VALIDATE}" "e2e"

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . example:grant:role --role ROLE_ADMIN ada 2>&1 | sed 's/\x1b\[[0-9;]*m//g'"
LAZY_GRANT_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

if grep -q 'user service resolved lazily: user "ada" known=false' <<<"${LAZY_GRANT_OUTPUT_STRING}"; then
    check_pass "the user service resolved lazily inside the command body (unknown user reported)"
else
    check_fail "the lazy-resolution marker did not print (${LAZY_GRANT_OUTPUT_STRING:-<empty>})"
fi

if grep -q 'user "ada" does not exist' <<<"${LAZY_GRANT_OUTPUT_STRING}"; then
    check_pass "the same invocation refused the unknown account the lazy resolve had just reported"
else
    check_fail "the refusal did not follow the lazy resolution (${LAZY_GRANT_OUTPUT_STRING:-<empty>})"
fi

check_section_end "LAZY SERVICE RESOLUTION" "${TAG_VALIDATE}" "e2e"

read -r -d '' EXAMPLE_SIGN_IN_SNIPPET <<'SNIPPET' || true
    SESSION_COOKIE_VALUE=$(wget -q -S -O /dev/null --header='Content-Type: application/json' --post-data='{"username":"editor","password":"editor"}' --header='Accept: application/json' "${EXAMPLE_BASE_URL}/login/" 2>&1 | sed -n 's/^ *Set-Cookie: *\([^;]*\).*/\1/p' | head -1)
    if [ -z "${SESSION_COOKIE_VALUE}" ]; then
        echo example_session=0
    else
        echo example_session=1
    fi
    SESSION_COOKIE_HEADER="Cookie: ${SESSION_COOKIE_VALUE}"
SNIPPET

read -r -d '' EXAMPLE_SIGN_OUT_SNIPPET <<'SNIPPET' || true
    wget -q -O /dev/null --header="${SESSION_COOKIE_HEADER}" "${EXAMPLE_BASE_URL}/logout/" 2>/dev/null || true
SNIPPET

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

check_section_start "OUTBOX FACTORIES END-TO-END" "${TAG_VALIDATE}" "e2e"

outbox_queue_depth() {
    local QUEUE_LIST_STRING
    QUEUE_LIST_STRING="$(docker_compose_no_log exec -T rabbitmq rabbitmqctl list_queues -q name messages </dev/null 2>/dev/null)" || return 0

    printf '%s\n' "${QUEUE_LIST_STRING}" | awk '"outbox_notice" == $1 { found = 1; print $2 } END { if (1 != found) print 0 }'
}
docker_compose_no_log exec -T rabbitmq rabbitmqctl purge_queue -q outbox_notice </dev/null >/dev/null 2>&1 || true
OUTBOX_QUEUE_BEFORE_STRING="$(outbox_queue_depth)"

OUTBOX_PENDING_BEFORE_STRING="$(e2e_mysql_scalar "melody_example_v3" "SELECT CONCAT(COUNT(*), ':', COALESCE(GROUP_CONCAT(id ORDER BY id), '')) FROM melody_outbox WHERE status = 'pending'")"
if [[ "0:" == "${OUTBOX_PENDING_BEFORE_STRING}" ]]; then
    check_pass "the outbox holds no pending row before the section runs, so each relay below takes this run's row"
else
    check_fail "the outbox holds pending rows an earlier run left (count:ids ${OUTBOX_PENDING_BEFORE_STRING:-<no answer>}); the relays below would publish them instead of this run's"
fi
OUTBOX_RELAY_REFERENCE_STRING="stack-e2e-relay-$(date +%s)"

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "ANONYMOUS_STATUS=\$(wget -q -S -O /dev/null \"\${EXAMPLE_BASE_URL}/outbox/status\" 2>&1 | sed -n 's/^ *HTTP\/[0-9.]* \([0-9]*\).*/\1/p' | head -1)
    echo \"anonymous_status=\${ANONYMOUS_STATUS:-none}\"
${EXAMPLE_SIGN_IN_SNIPPET}
    STATUS_BODY=\$(wget -q -O- --header=\"\${SESSION_COOKIE_HEADER}\" \"\${EXAMPLE_BASE_URL}/outbox/status\" 2>/dev/null || true)
    case \"\${STATUS_BODY}\" in
        *'\"success\":true'*) echo outbox_reachable=1 ;;
        *) echo outbox_reachable=0 ;;
    esac
    BEFORE_SENT=\$(printf '%s' \"\${STATUS_BODY}\" | grep -o '\"sent\":[0-9]*' | head -1 | cut -d: -f2)
    echo \"before_sent=\${BEFORE_SENT:-0}\"
    wget -q -O- --post-data='' --header=\"\${SESSION_COOKIE_HEADER}\" \"\${EXAMPLE_BASE_URL}/outbox/enqueue?reference=${OUTBOX_RELAY_REFERENCE_STRING}\" 2>/dev/null || true
    echo ''
    sleep 2
    go run . melody:outbox:relay --limit 1 >/tmp/outbox-relay.log 2>&1
    echo \"relay_status=\$?\"
    AFTER_BODY=\$(wget -q -O- --header=\"\${SESSION_COOKIE_HEADER}\" \"\${EXAMPLE_BASE_URL}/outbox/status\" 2>/dev/null || true)
    printf '%s\n' \"\${AFTER_BODY}\"
    AFTER_SENT=\$(printf '%s' \"\${AFTER_BODY}\" | grep -o '\"sent\":[0-9]*' | head -1 | cut -d: -f2)
    echo \"after_sent=\${AFTER_SENT:-0}\"
${EXAMPLE_SIGN_OUT_SNIPPET}"
OUTBOX_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

printf '%s\n' "${OUTBOX_OUTPUT_STRING}"

if ! grep -q 'outbox_reachable=1' <<<"${OUTBOX_OUTPUT_STRING}"; then
    check_fail "the dev-supervised example on EXAMPLE_BASE_URL is unreachable or lacks the outbox routes (stale supervised binary? reflex restarts it on .go/.env changes; ./dc restart dev forces a resync) — the outbox factories were not exercised"
    check_section_end "OUTBOX FACTORIES END-TO-END" "${TAG_VALIDATE}" "e2e"
else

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

if grep -q '"enqueued":true' <<<"${OUTBOX_OUTPUT_STRING}"; then
    check_pass "the http enqueue wrote through the lazily-resolved outbox store"
else
    check_fail "the http enqueue did not report \"enqueued\":true"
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

OUTBOX_QUEUE_AFTER_STRING="$(outbox_queue_depth)"
run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "AUTHORIZATION=\"Authorization: Basic \$(printf 'guest:guest' | base64)\"
    wget -q -O - --header=\"\${AUTHORIZATION}\" --header='Content-Type: application/json' --post-data='{\"count\":1,\"ackmode\":\"ack_requeue_false\",\"encoding\":\"auto\"}' 'http://rabbitmq:15672/api/queues/%2F/outbox_notice/get' 2>/dev/null"
OUTBOX_MESSAGE_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
OUTBOX_MESSAGE_ID_STRING="$(printf '%s' "${OUTBOX_MESSAGE_STRING}" | grep -o '"message_id":"melody-outbox-[0-9]*"' | head -1 | grep -o '[0-9]*"$' | tr -d '"' || true)"
OUTBOX_ROW_STATUS_STRING="$(e2e_mysql_scalar "melody_example_v3" "SELECT status FROM melody_outbox WHERE id = '${OUTBOX_MESSAGE_ID_STRING:-0}'")"
OUTBOX_REFERENCE_ROW_ID_STRING="$(e2e_mysql_scalar "melody_example_v3" "SELECT id FROM melody_outbox WHERE payload LIKE '%${OUTBOX_RELAY_REFERENCE_STRING}%' ORDER BY id DESC LIMIT 1")"
OUTBOX_QUEUE_LEFT_STRING="$(outbox_queue_depth)"
if [[ "0" == "${OUTBOX_QUEUE_BEFORE_STRING}" ]] && [[ "1" == "${OUTBOX_QUEUE_AFTER_STRING}" ]] && [[ -n "${OUTBOX_MESSAGE_ID_STRING}" ]] \
    && [[ "${OUTBOX_REFERENCE_ROW_ID_STRING}" == "${OUTBOX_MESSAGE_ID_STRING}" ]] \
    && [[ "sent" == "${OUTBOX_ROW_STATUS_STRING}" ]] && grep -q "${OUTBOX_RELAY_REFERENCE_STRING}" <<<"${OUTBOX_MESSAGE_STRING}" && [[ "0" == "${OUTBOX_QUEUE_LEFT_STRING}" ]]; then
    check_pass "the relayed notice reached outbox_notice as the one message there, carrying melody-outbox-${OUTBOX_MESSAGE_ID_STRING}, the id of the row the store marked sent (read out of band)"
else
    check_fail "the relayed notice was not the one message on the broker under its row's id (queue ${OUTBOX_QUEUE_BEFORE_STRING:-?} -> ${OUTBOX_QUEUE_AFTER_STRING:-?} -> ${OUTBOX_QUEUE_LEFT_STRING:-?}, message id ${OUTBOX_MESSAGE_ID_STRING:-<none>}, this run's row ${OUTBOX_REFERENCE_ROW_ID_STRING:-<none>}, status ${OUTBOX_ROW_STATUS_STRING:-<none>})"
fi

OUTBOX_LEASE_REFERENCE_STRING="stack-e2e-lease-$(date +%s)"
run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "redis_command() {
        ARGUMENTS=\"*\$#\r\n\"
        for ARGUMENT in \"\$@\"; do
            ARGUMENTS=\"\${ARGUMENTS}\\\$\${#ARGUMENT}\r\n\${ARGUMENT}\r\n\"
        done
        printf \"\${ARGUMENTS}\" | nc -w 2 redis 6379 | tr -d '\r'
    }
${EXAMPLE_SIGN_IN_SNIPPET}
    wget -q -O /dev/null --post-data='' --header=\"\${SESSION_COOKIE_HEADER}\" \"\${EXAMPLE_BASE_URL}/outbox/enqueue?reference=${OUTBOX_LEASE_REFERENCE_STRING}\" 2>/dev/null || true
${EXAMPLE_SIGN_OUT_SNIPPET}
    sleep 2
    echo \"lease_planted=\$(redis_command SET melody-example-v3:outbox:relay held-by-the-e2e-harness NX PX 30000)\"
    go run . melody:outbox:relay --limit 1 >/dev/null 2>&1
    echo \"held_relay_status=\$?\"
    echo held_run_done=1"
OUTBOX_LEASE_HELD_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
OUTBOX_LEASE_ROW_WHILE_HELD_STRING="$(e2e_mysql_scalar "melody_example_v3" "SELECT status FROM melody_outbox WHERE payload LIKE '%${OUTBOX_LEASE_REFERENCE_STRING}%' ORDER BY id DESC LIMIT 1")"
OUTBOX_QUEUE_WHILE_HELD_STRING="$(outbox_queue_depth)"
run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "printf '*2\r\n\$3\r\nDEL\r\n\$30\r\nmelody-example-v3:outbox:relay\r\n' | nc -w 2 redis 6379 | tr -d '\r' | sed 's/^/lease_removed=/'
    go run . melody:outbox:relay --limit 1 >/dev/null 2>&1
    echo \"free_relay_status=\$?\""
OUTBOX_LEASE_FREE_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
OUTBOX_LEASE_ROW_AFTER_STRING="$(e2e_mysql_scalar "melody_example_v3" "SELECT status FROM melody_outbox WHERE payload LIKE '%${OUTBOX_LEASE_REFERENCE_STRING}%' ORDER BY id DESC LIMIT 1")"
docker_compose_no_log exec -T rabbitmq rabbitmqctl purge_queue -q outbox_notice </dev/null >/dev/null 2>&1 || true
if grep -qx 'lease_planted=+OK' <<<"${OUTBOX_LEASE_HELD_STRING}" && grep -qx 'held_relay_status=0' <<<"${OUTBOX_LEASE_HELD_STRING}" \
    && [[ "pending" == "${OUTBOX_LEASE_ROW_WHILE_HELD_STRING}" ]] && [[ "0" == "${OUTBOX_QUEUE_WHILE_HELD_STRING}" ]] \
    && grep -qx 'lease_removed=:1' <<<"${OUTBOX_LEASE_FREE_STRING}" \
    && [[ "sent" == "${OUTBOX_LEASE_ROW_AFTER_STRING}" ]]; then
    check_pass "a relay run while another holder has the outbox lease publishes nothing (the row stays pending), and the next run after the lease is gone publishes it (read out of band)"
else
    check_fail "the outbox relay did not honour the shared lease: ${OUTBOX_LEASE_HELD_STRING:-<empty>} ${OUTBOX_LEASE_FREE_STRING:-<empty>}, row while held ${OUTBOX_LEASE_ROW_WHILE_HELD_STRING:-<none>}, queue while held ${OUTBOX_QUEUE_WHILE_HELD_STRING:-?}, after ${OUTBOX_LEASE_ROW_AFTER_STRING:-<none>}"
fi

check_section_end "OUTBOX FACTORIES END-TO-END" "${TAG_VALIDATE}" "e2e"

fi

check_section_start "MESSAGE BUS ASYNC TRANSPORT" "${TAG_VALIDATE}" "e2e"

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "STATUS_BODY=\$(wget -q -O- \"\${EXAMPLE_BASE_URL}/health\" 2>/dev/null || true)
    case \"\${STATUS_BODY}\" in
        *'\"success\":true'*) echo messagebus_reachable=1 ;;
        *) echo messagebus_reachable=0; exit 0 ;;
    esac
    set -m
    go run . melody:messagebus:consume --transport async --limit 0 >/tmp/messagebus-drain.log 2>&1 &
    DRAIN_PID=\$!
    set +m
    DRAIN_STARTED=0
    for _ in \$(seq 1 900); do
        if grep -q 'messagebus:consume\\] \\[started' /tmp/messagebus-drain.log 2>/dev/null; then
            DRAIN_STARTED=1
            break
        fi
        sleep 0.2
    done
    if [ \"\${DRAIN_STARTED}\" -ne 1 ]; then
        echo 'drain_start_timeout=1'
        cat /tmp/messagebus-drain.log
        kill -TERM -- -\${DRAIN_PID} 2>/dev/null || true
        wait \${DRAIN_PID} 2>/dev/null || true
        exit 0
    fi
    sleep 3
    kill -TERM -- -\${DRAIN_PID} 2>/dev/null || true
    wait \${DRAIN_PID} 2>/dev/null || true
    BEFORE_HANDLED=\$(grep -c 'welcome email sent' var/log/dev.log 2>/dev/null || true)
    echo \"before_handled=\${BEFORE_HANDLED:-0}\"
    ANONYMOUS_STATUS=\$(wget -q -S -O /dev/null --post-data='' \"\${EXAMPLE_BASE_URL}/messagebus/dispatch\" 2>&1 | sed -n 's/^ *HTTP\/[0-9.]* \([0-9]*\).*/\1/p' | head -1)
    echo \"anonymous_status=\${ANONYMOUS_STATUS:-none}\"
${EXAMPLE_SIGN_IN_SNIPPET}
    wget -q -O- --post-data='' --header=\"\${SESSION_COOKIE_HEADER}\" \"\${EXAMPLE_BASE_URL}/messagebus/dispatch\" 2>/dev/null || true
    echo ''
${EXAMPLE_SIGN_OUT_SNIPPET}
    sleep 2
    INLINE_HANDLED=\$(grep -c 'welcome email sent' var/log/dev.log 2>/dev/null || true)
    echo \"inline_handled=\${INLINE_HANDLED:-0}\"
    set -m
    go run . melody:messagebus:consume --transport async --limit 1 >/tmp/messagebus-consume.log 2>&1 &
    CONSUME_PID=\$!
    set +m
    CONSUME_EXITED=0
    for _ in \$(seq 1 900); do
        if ! kill -0 \${CONSUME_PID} 2>/dev/null; then
            CONSUME_EXITED=1
            break
        fi
        sleep 0.2
    done
    if [ \"\${CONSUME_EXITED}\" -ne 1 ]; then
        echo 'consume_timeout=1'
        kill -TERM -- -\${CONSUME_PID} 2>/dev/null || true
        wait \${CONSUME_PID} 2>/dev/null || true
        cat /tmp/messagebus-consume.log
        exit 0
    fi
    wait \${CONSUME_PID}
    echo \"consume_status=\$?\"
    AFTER_HANDLED=\$(grep -c 'welcome email sent' var/log/dev.log 2>/dev/null || true)
    echo \"after_handled=\${AFTER_HANDLED:-0}\"
    grep 'welcome email sent' var/log/dev.log 2>/dev/null | tail -1 | sed 's/^/welcome_record=/'"
MESSAGE_BUS_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

printf '%s\n' "${MESSAGE_BUS_OUTPUT_STRING}"

if ! grep -q 'messagebus_reachable=1' <<<"${MESSAGE_BUS_OUTPUT_STRING}"; then
    check_fail "the dev-supervised example on EXAMPLE_BASE_URL is unreachable (reflex restarts it on .go/.env changes; ./dc restart dev forces a resync) — nothing was exercised: no message was dispatched and no consumer ran, this is not a message bus failure"
    check_section_end "MESSAGE BUS ASYNC TRANSPORT" "${TAG_VALIDATE}" "e2e"
elif grep -q 'drain_start_timeout=1' <<<"${MESSAGE_BUS_OUTPUT_STRING}"; then
    check_fail "the draining consumer never printed its start marker within the wait budget (cold build cache still compiling?) — the queue was NOT drained, so nothing below would have been this run's own message; this is not a message bus failure"
    check_section_end "MESSAGE BUS ASYNC TRANSPORT" "${TAG_VALIDATE}" "e2e"
elif grep -q 'consume_timeout=1' <<<"${MESSAGE_BUS_OUTPUT_STRING}"; then
    check_fail "melody:messagebus:consume --limit 1 never exited within the wait budget — it received no message to consume, so the async delivery could not be observed"
    check_section_end "MESSAGE BUS ASYNC TRANSPORT" "${TAG_VALIDATE}" "e2e"
else

if grep -q 'anonymous_status=401' <<<"${MESSAGE_BUS_OUTPUT_STRING}"; then
    check_pass "POST /messagebus/dispatch refuses an anonymous client with 401"
else
    check_fail "POST /messagebus/dispatch did not answer 401 to an anonymous client ($(printf '%s' "${MESSAGE_BUS_OUTPUT_STRING}" | grep -o 'anonymous_status=[a-z0-9]*' | head -1)) — the dispatch door is public"
fi

if grep -q 'example_session=1' <<<"${MESSAGE_BUS_OUTPUT_STRING}"; then
    check_pass "the seeded editor signed in on the supervised example and the dispatch carries its session"
else
    check_fail "the seeded editor could not sign in on the supervised example — the dispatch was sent without a session"
fi

if grep -q '"status":"dispatched"' <<<"${MESSAGE_BUS_OUTPUT_STRING}"; then
    check_pass "POST /messagebus/dispatch dispatched the message on the supervised application"
else
    check_fail "POST /messagebus/dispatch did not report \"status\":\"dispatched\""
fi

MESSAGE_BUS_BEFORE_INTEGER="$(printf '%s' "${MESSAGE_BUS_OUTPUT_STRING}" | grep -o 'before_handled=[0-9]*' | head -1 | cut -d= -f2 || true)"
MESSAGE_BUS_INLINE_INTEGER="$(printf '%s' "${MESSAGE_BUS_OUTPUT_STRING}" | grep -o 'inline_handled=[0-9]*' | head -1 | cut -d= -f2 || true)"
MESSAGE_BUS_AFTER_INTEGER="$(printf '%s' "${MESSAGE_BUS_OUTPUT_STRING}" | grep -o 'after_handled=[0-9]*' | head -1 | cut -d= -f2 || true)"

if [[ "${MESSAGE_BUS_INLINE_INTEGER:-0}" -eq "${MESSAGE_BUS_BEFORE_INTEGER:-0}" ]]; then
    check_pass "the handler had NOT run after the http dispatch (${MESSAGE_BUS_BEFORE_INTEGER:-0} -> ${MESSAGE_BUS_INLINE_INTEGER:-0}) — the message went to the async transport instead of being handled inline"
else
    check_fail "the handler ran during the http dispatch (${MESSAGE_BUS_BEFORE_INTEGER:-0} -> ${MESSAGE_BUS_INLINE_INTEGER:-0}) — the message was handled inline and never reached the async transport"
fi

if grep -q 'consume_status=0' <<<"${MESSAGE_BUS_OUTPUT_STRING}"; then
    check_pass "melody:messagebus:consume --transport async --limit 1 ran as a separate process and exited zero"
else
    check_fail "melody:messagebus:consume --transport async --limit 1 did not exit zero"
fi

if [[ "$((${MESSAGE_BUS_AFTER_INTEGER:-0} - ${MESSAGE_BUS_INLINE_INTEGER:-0}))" -eq 1 ]]; then
    check_pass "the separate consumer handled exactly one message (${MESSAGE_BUS_INLINE_INTEGER:-0} -> ${MESSAGE_BUS_AFTER_INTEGER:-0})"
else
    check_fail "the marker moved by $((${MESSAGE_BUS_AFTER_INTEGER:-0} - ${MESSAGE_BUS_INLINE_INTEGER:-0})) after the consume (${MESSAGE_BUS_INLINE_INTEGER:-0} -> ${MESSAGE_BUS_AFTER_INTEGER:-0}), wanted exactly 1"
fi

MESSAGE_BUS_WELCOME_RECORD_STRING="$(printf '%s' "${MESSAGE_BUS_OUTPUT_STRING}" | grep -o '^welcome_record=.*' | head -1 | cut -d= -f2- || true)"
if grep -qE '^\{"message":"welcome email sent","level":"info","time":"[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}\.[0-9]{9}Z","context":\{.*"processId":"[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}"' <<<"${MESSAGE_BUS_WELCOME_RECORD_STRING}"; then
    check_pass "the consumer's record is one json line: message, level, a full-width UTC stamp and the consumer's process id"
else
    check_fail "the consumer's record is not in the journal's json form (${MESSAGE_BUS_WELCOME_RECORD_STRING:-<none>})"
fi

check_section_end "MESSAGE BUS ASYNC TRANSPORT" "${TAG_VALIDATE}" "e2e"

fi

check_section_start "ENCRYPT FACTORY COMMAND" "${TAG_VALIDATE}" "e2e"

ENCRYPT_PLANT_USER_STRING="$(e2e_mysql_scalar "melody_example_v3" "SELECT id FROM melody_example_v3_user WHERE id NOT IN (SELECT user_identifier FROM melody_example_v3_two_factor) ORDER BY id LIMIT 1")"
e2e_mysql_scalar "melody_example_v3" "INSERT INTO melody_example_v3_two_factor (user_identifier, secret, recovery_codes, created_at) VALUES ('${ENCRYPT_PLANT_USER_STRING:-none}', 'PLAINTEXT-SECRET-E2E', 'plaintext-recovery-e2e', NOW())" >/dev/null

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "BEFORE_COUNT=\$(grep -c 'encrypt database migration finished' var/log/dev.log 2>/dev/null || true); go run . melody:encrypt:database --table melody_example_v3_two_factor --primary-key user_identifier --column secret --column recovery_codes --mode encrypt >/tmp/encrypt-database.log 2>&1; echo status=\$?; AFTER_COUNT=\$(grep -c 'encrypt database migration finished' var/log/dev.log 2>/dev/null || true); echo \"migration_finished_before=\${BEFORE_COUNT:-0}\"; echo \"migration_finished_after=\${AFTER_COUNT:-0}\""
ENCRYPT_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

if grep -q 'status=0' <<<"${ENCRYPT_OUTPUT_STRING}"; then
    check_pass "melody:encrypt:database resolved its database through the factory and exited zero"
else
    check_fail "melody:encrypt:database did not exit zero (${ENCRYPT_OUTPUT_STRING:-<empty>})"
fi

ENCRYPT_MARKER_BEFORE_INTEGER="$(printf '%s' "${ENCRYPT_OUTPUT_STRING}" | grep -o 'migration_finished_before=[0-9]*' | head -1 | cut -d= -f2 || true)"
ENCRYPT_MARKER_AFTER_INTEGER="$(printf '%s' "${ENCRYPT_OUTPUT_STRING}" | grep -o 'migration_finished_after=[0-9]*' | head -1 | cut -d= -f2 || true)"

if [[ "${ENCRYPT_MARKER_AFTER_INTEGER:-0}" -gt "${ENCRYPT_MARKER_BEFORE_INTEGER:-0}" ]]; then
    check_pass "the bulk migration ran to completion over the factory-resolved database (${ENCRYPT_MARKER_BEFORE_INTEGER:-0} -> ${ENCRYPT_MARKER_AFTER_INTEGER:-0})"
else
    check_fail "the migration-finished marker did not appear (${ENCRYPT_MARKER_BEFORE_INTEGER:-0} -> ${ENCRYPT_MARKER_AFTER_INTEGER:-0}), so nothing proves the bulk path ran"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "grep 'encrypt database migration finished' var/log/dev.log 2>/dev/null | tail -1 | grep -o '\"rows\":[0-9]*' | sed 's/^/finished_/'"
ENCRYPT_ROWS_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
ENCRYPT_PLANTED_STATE_STRING="$(e2e_mysql_scalar "melody_example_v3" "SELECT CONCAT(LEFT(secret, 11) = CONCAT('<ENC>', CHAR(0), 'gcm1', CHAR(0)), LEFT(recovery_codes, 11) = CONCAT('<ENC>', CHAR(0), 'gcm1', CHAR(0)), secret = 'PLAINTEXT-SECRET-E2E') FROM melody_example_v3_two_factor WHERE user_identifier = '${ENCRYPT_PLANT_USER_STRING:-none}'")"
run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . melody:encrypt:database --table melody_example_v3_two_factor --primary-key user_identifier --column secret --column recovery_codes --mode reencrypt --target-key example-2027 >/tmp/encrypt-rotate.log 2>&1; echo rotate_status=\$?
    FAILED_BEFORE=\$(grep -c '\"message\":\"encrypt database migration failed\"' var/log/dev.log 2>/dev/null || true)
    go run . melody:encrypt:database --table melody_example_v3_two_factor --primary-key user_identifier --column secret --column recovery_codes --mode reencrypt --target-key no-such-key >/tmp/encrypt-rotate.log 2>&1; echo unknown_status=\$?
    FAILED_AFTER=\$(grep -c '\"message\":\"encrypt database migration failed\"' var/log/dev.log 2>/dev/null || true)
    if [ \"\${FAILED_AFTER:-0}\" -eq \$((\${FAILED_BEFORE:-0} + 1)) ] && grep '\"message\":\"encrypt database migration failed\"' var/log/dev.log | tail -1 | grep -q '\"keyId\":\"no-such-key\".*\"processedRows\":0'; then echo unknown_named=1; else echo \"unknown_named=0 (failure lines \${FAILED_BEFORE:-0} -> \${FAILED_AFTER:-0})\"; fi
    rm -f /tmp/encrypt-rotate.log"
ENCRYPT_ROTATION_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
ENCRYPT_ROTATED_KEYS_STRING="$(e2e_mysql_scalar "melody_example_v3" "SELECT CONCAT(SUBSTRING_INDEX(SUBSTRING(secret, 12), ':', 1), '/', SUBSTRING_INDEX(SUBSTRING(recovery_codes, 12), ':', 1)) FROM melody_example_v3_two_factor WHERE user_identifier = '${ENCRYPT_PLANT_USER_STRING:-none}'")"
if grep -qx 'rotate_status=0' <<<"${ENCRYPT_ROTATION_STRING}" && [[ "example-2027/example-2027" == "${ENCRYPT_ROTATED_KEYS_STRING}" ]] \
    && grep -qx 'unknown_status=1' <<<"${ENCRYPT_ROTATION_STRING}" && grep -qx 'unknown_named=1' <<<"${ENCRYPT_ROTATION_STRING}"; then
    check_pass "--mode reencrypt --target-key example-2027 moved both columns of the planted row onto the next key (read out of band), and an unlisted key is refused before a row is written"
else
    check_fail "the key rotation did not hold: ${ENCRYPT_ROTATION_STRING:-<empty>}, planted row keys ${ENCRYPT_ROTATED_KEYS_STRING:-<no row>}"
fi

e2e_mysql_scalar "melody_example_v3" "DELETE FROM melody_example_v3_two_factor WHERE user_identifier = '${ENCRYPT_PLANT_USER_STRING:-none}'" >/dev/null
if [[ -n "${ENCRYPT_PLANT_USER_STRING}" ]] && grep -qx 'finished_"rows":1' <<<"${ENCRYPT_ROWS_STRING}" && [[ "110" == "${ENCRYPT_PLANTED_STATE_STRING}" ]]; then
    check_pass "the plaintext row planted out of band is the one row the migration processed, and both its columns now carry the encryption marker"
else
    check_fail "the planted plaintext row was not encrypted as the one row processed (user ${ENCRYPT_PLANT_USER_STRING:-<none>}, ${ENCRYPT_ROWS_STRING:-<no finish record>}, secret/codes marked and still plain: ${ENCRYPT_PLANTED_STATE_STRING:-<no row>})"
fi

check_section_end "ENCRYPT FACTORY COMMAND" "${TAG_VALIDATE}" "e2e"

check_section_start "CRON RUNNER FLAG DEFAULT" "${TAG_VALIDATE}" "e2e"

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . product:list 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
PRODUCT_DEFAULT_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

if grep -q 'product list: limit=5' <<<"${PRODUCT_DEFAULT_OUTPUT_STRING}"; then
    check_pass "product:list without --limit reads back the declared default (limit=5)"
else
    check_fail "product:list without --limit did not honor the declared default of 5"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . product:list --limit 2 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
PRODUCT_EXPLICIT_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

if grep -q 'product list: limit=2' <<<"${PRODUCT_EXPLICIT_OUTPUT_STRING}"; then
    check_pass "product:list --limit 2 overrides the declared default (limit=2)"
else
    check_fail "product:list --limit 2 did not override the declared default"
fi

check_section_end "CRON RUNNER FLAG DEFAULT" "${TAG_VALIDATE}" "e2e"

check_section_start "GRACEFUL SIGNAL SHUTDOWN" "${TAG_VALIDATE}" "e2e"

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "WORK_DIRECTORY=/tmp/example-signal-e2e
    rm -rf \"\${WORK_DIRECTORY}\"
    mkdir -p \"\${WORK_DIRECTORY}\"
    if ! go build -o \"\${WORK_DIRECTORY}/example-signal\" . >/tmp/example-signal-build.log 2>&1; then
        echo build_failed=1
        cat /tmp/example-signal-build.log
        exit 0
    fi
    cp .env \"\${WORK_DIRECTORY}/.env\"
    cp -r public \"\${WORK_DIRECTORY}/public\"
    printf 'MELODY_HTTP_ADDRESS=:18080\n' > \"\${WORK_DIRECTORY}/.env.local\"
    cd \"\${WORK_DIRECTORY}\" || exit 1
    ./example-signal > /tmp/example-signal.log 2>&1 &
    APP_PID=\$!
    READY=0
    for _ in \$(seq 1 150); do
        if wget -q -O /dev/null http://127.0.0.1:18080/health 2>/dev/null; then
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
        tail -30 /tmp/example-signal.log
        kill \${APP_PID} 2>/dev/null || true
        wait \${APP_PID} 2>/dev/null || true
        rm -rf \"\${WORK_DIRECTORY}\" /tmp/example-signal.log /tmp/example-signal-build.log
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
    rm -rf \"\${WORK_DIRECTORY}\" /tmp/example-signal.log /tmp/example-signal-build.log"
SIGNAL_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

printf '%s\n' "${SIGNAL_OUTPUT_STRING}"

if grep -q 'build_failed=1' <<<"${SIGNAL_OUTPUT_STRING}"; then
    check_fail "the example did not build, so the signal path was not exercised"
elif ! grep -q 'ready=1' <<<"${SIGNAL_OUTPUT_STRING}"; then
    check_fail "the built example never answered /health within the readiness budget, so the signal path was not exercised"
else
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

check_section_end "GRACEFUL SIGNAL SHUTDOWN" "${TAG_VALIDATE}" "e2e"

check_section_start "V3 DATABASE HANDLES ON EXIT" "${TAG_VALIDATE}" "e2e"

V3_HANDLES_ABORTED_STATEMENT_STRING="SELECT VARIABLE_VALUE FROM performance_schema.global_status WHERE VARIABLE_NAME='Aborted_clients'"
V3_HANDLES_ABORTED_BEFORE_STRING="$(e2e_mysql_scalar "melody_example_v3" "${V3_HANDLES_ABORTED_STATEMENT_STRING}")"
run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "WORK_DIRECTORY=/tmp/example-handles-e2e
    rm -rf \"\${WORK_DIRECTORY}\"
    mkdir -p \"\${WORK_DIRECTORY}\"
    if ! go build -o \"\${WORK_DIRECTORY}/example-handles\" . >/tmp/example-handles-build.log 2>&1; then
        echo build_failed=1
        exit 0
    fi
    cp .env \"\${WORK_DIRECTORY}/.env\"
    cp -r public \"\${WORK_DIRECTORY}/public\"
    printf 'MELODY_HTTP_ADDRESS=:18086\n' > \"\${WORK_DIRECTORY}/.env.local\"
    cd \"\${WORK_DIRECTORY}\" || exit 1
    setsid sh -c './example-handles >/tmp/example-handles.log 2>&1 & echo \$! > example-handles.pid; wait \$!; echo \$? > example-handles.exit' >/dev/null 2>&1 &
    READY=0
    for _ in \$(seq 1 150); do
        if wget -q -O /dev/null http://127.0.0.1:18086/health 2>/dev/null; then
            READY=1
            break
        fi
        sleep 0.2
    done
    echo \"handles_ready=\${READY}\"
    echo \"handles_pid=\$(cat example-handles.pid 2>/dev/null)\""
V3_HANDLES_START_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
V3_HANDLES_PID_STRING="$(printf '%s' "${V3_HANDLES_START_STRING}" | grep -o '^handles_pid=[0-9]*' | cut -d= -f2 || true)"
V3_HANDLES_COUNT_STATEMENT_STRING="SELECT COUNT(*) FROM performance_schema.session_connect_attrs WHERE ATTR_NAME='_pid' AND ATTR_VALUE='${V3_HANDLES_PID_STRING:-none}'"
V3_HANDLES_IDLE_STRING="$(e2e_mysql_scalar "melody_example_v3" "${V3_HANDLES_COUNT_STATEMENT_STRING}")"
run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "wget -q -O /dev/null --header='Content-Type: application/json' --post-data='{\"username\":\"handles-probe\",\"password\":\"wrong\"}' http://127.0.0.1:18086/login/ 2>/dev/null || true"
V3_HANDLES_SERVING_STRING="$(e2e_mysql_scalar "melody_example_v3" "${V3_HANDLES_COUNT_STATEMENT_STRING}")"

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "cd /tmp/example-handles-e2e || exit 0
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
    cd / && rm -rf /tmp/example-handles-e2e /tmp/example-handles.log /tmp/example-handles-build.log"
V3_HANDLES_STOP_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
V3_HANDLES_AFTER_STRING="$(e2e_mysql_scalar "melody_example_v3" "${V3_HANDLES_COUNT_STATEMENT_STRING}")"
V3_HANDLES_ABORTED_AFTER_STRING="$(e2e_mysql_scalar "melody_example_v3" "${V3_HANDLES_ABORTED_STATEMENT_STRING}")"

if grep -qx 'handles_ready=1' <<<"${V3_HANDLES_START_STRING}" && [[ -n "${V3_HANDLES_PID_STRING}" ]] \
    && [[ "0" == "${V3_HANDLES_IDLE_STRING}" ]] \
    && [[ "${V3_HANDLES_SERVING_STRING}" =~ ^[0-9]+$ ]] && [[ 0 -lt ${V3_HANDLES_SERVING_STRING} ]] \
    && grep -qx 'handles_exit=0' <<<"${V3_HANDLES_STOP_STRING}" && [[ "0" == "${V3_HANDLES_AFTER_STRING}" ]] \
    && [[ -n "${V3_HANDLES_ABORTED_BEFORE_STRING}" ]] && [[ "${V3_HANDLES_ABORTED_BEFORE_STRING}" == "${V3_HANDLES_ABORTED_AFTER_STRING}" ]]; then
    check_pass "a process that answered only /health held no mysql connection, a sign-in opened the catalogue, and a graceful stop closed the ${V3_HANDLES_SERVING_STRING} connection(s) it held, none of them aborted (read out of band by its pid and the server's Aborted_clients)"
else
    check_fail "the process did not close its connections (ready/pid ${V3_HANDLES_START_STRING:-<none>}, idle ${V3_HANDLES_IDLE_STRING:-?}, serving ${V3_HANDLES_SERVING_STRING:-?}, ${V3_HANDLES_STOP_STRING:-<no exit>}, after ${V3_HANDLES_AFTER_STRING:-?}, Aborted_clients ${V3_HANDLES_ABORTED_BEFORE_STRING:-?} -> ${V3_HANDLES_ABORTED_AFTER_STRING:-?})"
fi

check_section_end "V3 DATABASE HANDLES ON EXIT" "${TAG_VALIDATE}" "e2e"

check_section_start "V3 TRACE EXPORT" "${TAG_VALIDATE}" "e2e"

new_trace_id() {
    od -An -tx1 -N16 /dev/urandom | tr -d ' \n'
}
V3_TRACE_SERVED_STRING="$(new_trace_id)"
V3_TRACE_FLUSHED_STRING="$(new_trace_id)"
V3_TRACE_KILLED_STRING="$(new_trace_id)"
V3_TRACE_SINCE_STRING="$(date -u +%Y-%m-%dT%H:%M:%SZ)"

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "wget -q -O /dev/null --header='traceparent: 00-${V3_TRACE_SERVED_STRING}-00f067aa0ba902b7-01' \"\${EXAMPLE_BASE_URL}/health\" 2>/dev/null
    WORK_DIRECTORY=/tmp/example-trace-e2e
    rm -rf \"\${WORK_DIRECTORY}\"
    mkdir -p \"\${WORK_DIRECTORY}\"
    if ! go build -o \"\${WORK_DIRECTORY}/example-trace\" . >/tmp/example-trace-build.log 2>&1; then
        echo build_failed=1
        exit 0
    fi
    cp .env \"\${WORK_DIRECTORY}/.env\"
    cp -r public \"\${WORK_DIRECTORY}/public\"
    printf 'MELODY_HTTP_ADDRESS=:18087\n' > \"\${WORK_DIRECTORY}/.env.local\"
    cd \"\${WORK_DIRECTORY}\" || exit 1
    for ARM in INT:${V3_TRACE_FLUSHED_STRING} KILL:${V3_TRACE_KILLED_STRING}; do
        SIGNAL=\${ARM%%:*}
        TRACE=\${ARM#*:}
        ./example-trace >/tmp/example-trace.log 2>&1 &
        APP_PID=\$!
        READY=0
        for _ in \$(seq 1 150); do
            if wget -q -O /dev/null http://127.0.0.1:18087/health 2>/dev/null; then
                READY=1
                break
            fi
            sleep 0.2
        done
        echo \"trace_ready_\${SIGNAL}=\${READY}\"
        sleep 6
        wget -q -O /dev/null --header=\"traceparent: 00-\${TRACE}-00f067aa0ba902b7-01\" http://127.0.0.1:18087/health 2>/dev/null
        kill -\${SIGNAL} \${APP_PID} 2>/dev/null
        wait \${APP_PID} 2>/dev/null
        echo \"trace_exit_\${SIGNAL}=\$?\"
    done
    cd / && rm -rf \"\${WORK_DIRECTORY}\" /tmp/example-trace.log /tmp/example-trace-build.log"
V3_TRACE_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
printf '%s\n' "${V3_TRACE_OUTPUT_STRING}"

trace_seen() {
    printf '%s' "${V3_TRACE_COLLECTOR_LOG_STRING}" | grep -c "Trace ID *: ${1}" || true
}
sleep 7
for _ in $(seq 1 24); do
    V3_TRACE_COLLECTOR_LOG_STRING="$(docker_compose_no_log --profile all logs --no-log-prefix --since "${V3_TRACE_SINCE_STRING}" otel-collector 2>/dev/null || true)"
    if [[ "0" != "$(trace_seen "${V3_TRACE_SERVED_STRING}")" ]] && [[ "0" != "$(trace_seen "${V3_TRACE_FLUSHED_STRING}")" ]]; then
        break
    fi
    sleep 1
done

if [[ "1" == "$(trace_seen "${V3_TRACE_SERVED_STRING}")" ]] && grep -q 'service.name: Str(melody.example)' <<<"${V3_TRACE_COLLECTOR_LOG_STRING}"; then
    check_pass "a request carrying a trace context reached the collector as one span under that trace id, from the melody.example service"
else
    check_fail "the served request's span did not reach the collector (trace ${V3_TRACE_SERVED_STRING} seen $(trace_seen "${V3_TRACE_SERVED_STRING}") times)"
fi

if grep -qx 'trace_ready_INT=1' <<<"${V3_TRACE_OUTPUT_STRING}" && grep -qx 'trace_exit_INT=0' <<<"${V3_TRACE_OUTPUT_STRING}" \
    && grep -qx 'trace_ready_KILL=1' <<<"${V3_TRACE_OUTPUT_STRING}" && grep -qx 'trace_exit_KILL=137' <<<"${V3_TRACE_OUTPUT_STRING}" \
    && [[ "1" == "$(trace_seen "${V3_TRACE_FLUSHED_STRING}")" ]] && [[ "0" == "$(trace_seen "${V3_TRACE_KILLED_STRING}")" ]]; then
    check_pass "the span of a request answered inside the batch interval reaches the collector when SIGINT stops the process, and is lost when SIGKILL does: the teardown flushed it"
else
    check_fail "the teardown did not flush the batched span ($(printf '%s' "${V3_TRACE_OUTPUT_STRING}" | grep -o '^trace_[a-z_A-Z]*=[0-9]*' | tr '\n' ' '); flushed seen $(trace_seen "${V3_TRACE_FLUSHED_STRING}"), killed seen $(trace_seen "${V3_TRACE_KILLED_STRING}"))"
fi

check_section_end "V3 TRACE EXPORT" "${TAG_VALIDATE}" "e2e"

check_section_start "TEARDOWN BUDGET" "${TAG_VALIDATE}" "e2e"

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "WORK_DIRECTORY=/tmp/example-teardown-e2e
    rm -rf \"\${WORK_DIRECTORY}\"
    mkdir -p \"\${WORK_DIRECTORY}\"
    if ! go build -o \"\${WORK_DIRECTORY}/example-teardown\" . >/tmp/example-teardown-build.log 2>&1; then
        echo build_failed=1
        cat /tmp/example-teardown-build.log
        exit 0
    fi
    cp .env \"\${WORK_DIRECTORY}/.env\"
    cp -r public \"\${WORK_DIRECTORY}/public\"
    cd \"\${WORK_DIRECTORY}\" || exit 1
    for BUDGET in 1ms 0s; do
        printf 'MELODY_HTTP_ADDRESS=:18084\nMELODY_TEARDOWN_TIMEOUT=%s\n' \"\${BUDGET}\" > .env.local
        ./example-teardown > /tmp/example-teardown-\${BUDGET}.log 2>&1 &
        APP_PID=\$!
        READY=0
        for _ in \$(seq 1 150); do
            if wget -q -O /dev/null http://127.0.0.1:18084/health 2>/dev/null; then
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
            tail -30 /tmp/example-teardown-\${BUDGET}.log
            kill \${APP_PID} 2>/dev/null || true
            wait \${APP_PID} 2>/dev/null || true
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
        grep -c 'did not return within 1ms' /tmp/example-teardown-\${BUDGET}.log | sed \"s/^/abandoned_names_1ms_\${BUDGET}=/\"
        grep -c 'failed to close service container.*\"budget\":\"\([0-9.]*[µn]s\|0s\)\"' /tmp/example-teardown-\${BUDGET}.log | sed \"s/^/close_cut_under_a_millisecond_\${BUDGET}=/\"
    done
    rm -rf \"\${WORK_DIRECTORY}\" /tmp/example-teardown-*.log"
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

    if ! grep -q 'ready_0s=1' <<<"${TEARDOWN_OUTPUT_STRING}"; then
        check_fail "the built example never answered /health under a 0s teardown budget — zero must be admitted at boot as the documented no-deadline"
    elif grep -qx 'exit_0s=0' <<<"${TEARDOWN_OUTPUT_STRING}"; then
        check_pass "a declared teardown budget of 0s (no deadline) is admitted at boot and a healthy teardown exits zero under it"
    else
        check_fail "a declared teardown budget of 0s did not exit zero ($(printf '%s' "${TEARDOWN_OUTPUT_STRING}" | grep -o 'exit_0s=[0-9]*' || echo 'no exit status captured'))"
    fi
fi

check_section_end "TEARDOWN BUDGET" "${TAG_VALIDATE}" "e2e"

check_section_start "HTTP SHUTDOWN TIMEOUT" "${TAG_VALIDATE}" "e2e"

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "WORK_DIRECTORY=/tmp/example-shutdown-timeout-e2e
    rm -rf \"\${WORK_DIRECTORY}\"
    mkdir -p \"\${WORK_DIRECTORY}\"
    if ! go build -o \"\${WORK_DIRECTORY}/example-shutdown-timeout\" . >/tmp/example-shutdown-timeout-build.log 2>&1; then
        echo build_failed=1
        cat /tmp/example-shutdown-timeout-build.log
        exit 0
    fi
    cp .env \"\${WORK_DIRECTORY}/.env\"
    cp -r public \"\${WORK_DIRECTORY}/public\"
    cd \"\${WORK_DIRECTORY}\" || exit 1
    for BUDGET in 0s 250ms; do
        printf 'MELODY_HTTP_ADDRESS=:18088\nMELODY_HTTP_SHUTDOWN_TIMEOUT=%s\n' \"\${BUDGET}\" > .env.local
        ./example-shutdown-timeout > /tmp/example-shutdown-timeout-\${BUDGET}.log 2>&1 &
        APP_PID=\$!
        READY=0
        for _ in \$(seq 1 150); do
            if wget -q -O /dev/null http://127.0.0.1:18088/health 2>/dev/null; then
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
        grep -c 'http shutdown timeout must be positive' /tmp/example-shutdown-timeout-\${BUDGET}.log | sed \"s/^/refused_by_name_\${BUDGET}=/\"
    done
    rm -rf \"\${WORK_DIRECTORY}\" /tmp/example-shutdown-timeout-*.log"
SHUTDOWN_TIMEOUT_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

printf '%s\n' "${SHUTDOWN_TIMEOUT_OUTPUT_STRING}"

if grep -q 'build_failed=1' <<<"${SHUTDOWN_TIMEOUT_OUTPUT_STRING}"; then
    check_fail "the example did not build, so the http shutdown timeout was not exercised"
else
    if grep -qx 'ready_0s=0' <<<"${SHUTDOWN_TIMEOUT_OUTPUT_STRING}" \
        && grep -qx 'exit_0s=1' <<<"${SHUTDOWN_TIMEOUT_OUTPUT_STRING}" \
        && grep -qx 'refused_by_name_0s=[1-9][0-9]*' <<<"${SHUTDOWN_TIMEOUT_OUTPUT_STRING}"; then
        check_pass "a declared http shutdown timeout of 0s is refused at boot by the configuration's own message and the process exits 1"
    else
        check_fail "a declared http shutdown timeout of 0s was not refused at boot by name ($(printf '%s' "${SHUTDOWN_TIMEOUT_OUTPUT_STRING}" | grep -o 'ready_0s=[0-9]*\|exit_0s=[0-9]*\|refused_by_name_0s=[0-9]*' | tr '\n' ' ')) — the value in .env.local is not reaching the http configuration"
    fi

    if grep -qx 'ready_250ms=1' <<<"${SHUTDOWN_TIMEOUT_OUTPUT_STRING}" \
        && grep -qx 'exit_250ms=0' <<<"${SHUTDOWN_TIMEOUT_OUTPUT_STRING}"; then
        check_pass "a declared http shutdown timeout of 250ms is admitted at boot and a healthy shutdown exits zero under it"
    else
        check_fail "a declared http shutdown timeout of 250ms was not admitted or the shutdown did not exit zero ($(printf '%s' "${SHUTDOWN_TIMEOUT_OUTPUT_STRING}" | grep -o 'ready_250ms=[0-9]*\|exit_250ms=[0-9]*' | tr '\n' ' '))"
    fi
fi

check_section_end "HTTP SHUTDOWN TIMEOUT" "${TAG_VALIDATE}" "e2e"

check_section_start "WIRING GENERATE" "${TAG_VALIDATE}" "e2e"

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "rm -f /tmp/wiring_gen_check.go
    go run . melody:wiring:generate --package generated --function RegisterGeneratedServices --strict --out /tmp/wiring_gen_check.go >/tmp/wiring-generate.log 2>&1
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

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . melody:wiring:generate --package generated --function RegisterGeneratedServices 2>/dev/null | head -c 1 | od -An -c | tr -d ' '"
if [[ "$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | tr -d '[:space:]')" == "/" ]]; then
    check_pass "melody:wiring:generate on stdout begins with the generated source, not with the report"
else
    check_fail "melody:wiring:generate on stdout does not begin with the generated source (first byte: ${RUN_IN_DEV_OUTPUT_STRING})"
fi

check_section_end "WIRING GENERATE" "${TAG_VALIDATE}" "e2e"

check_section_start "OPENAPI GENERATE" "${TAG_VALIDATE}" "e2e"

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "rm -f /tmp/openapi_check.json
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

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . melody:openapi:generate 2>/dev/null | head -c 1 | od -An -c | tr -d ' '"
if [[ "$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | tr -d '[:space:]')" == "{" ]]; then
    check_pass "melody:openapi:generate on stdout begins with the document, not with the run banner"
else
    check_fail "melody:openapi:generate on stdout does not begin with the document (first byte: ${RUN_IN_DEV_OUTPUT_STRING})"
fi

check_section_end "OPENAPI GENERATE" "${TAG_VALIDATE}" "e2e"

check_section_start "PARAMETER SECRETS" "${TAG_VALIDATE}" "e2e"

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . debug:parameters --format json 2>/dev/null"
SECRETS_JSON_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | tr -d ' \n\t')"

MYSQL_PASSWORD_ENTRY_STRING="$(printf '%s' "${SECRETS_JSON_STRING}" | grep -o '"name":"MYSQL_PASSWORD"[^}]*' | head -1 || true)"
if grep -q '"value":"\*\*\*\*\*\*\*\*"' <<<"${MYSQL_PASSWORD_ENTRY_STRING}" && grep -q '"isSecret":true' <<<"${MYSQL_PASSWORD_ENTRY_STRING}"; then
    check_pass "MYSQL_PASSWORD is marked secret and its value is redacted"
else
    check_fail "MYSQL_PASSWORD is not redacted: ${MYSQL_PASSWORD_ENTRY_STRING:-<entry missing>}"
fi

if [[ "" = "${MYSQL_PASSWORD_ENTRY_STRING}" ]]; then
    check_fail "the MYSQL_PASSWORD entry is missing from debug:parameters, so nothing was inspected for a raw credential"
elif grep -q 'melody' <<<"${MYSQL_PASSWORD_ENTRY_STRING}"; then
    check_fail "the MYSQL_PASSWORD entry leaks the raw credential: ${MYSQL_PASSWORD_ENTRY_STRING}"
else
    check_pass "the MYSQL_PASSWORD entry carries no raw credential"
fi

S3_SECRET_ENTRY_STRING="$(printf '%s' "${SECRETS_JSON_STRING}" | grep -o '"name":"S3_SECRET_KEY"[^}]*' | head -1 || true)"
if grep -q '"value":"\*\*\*\*\*\*\*\*"' <<<"${S3_SECRET_ENTRY_STRING}" && grep -q '"isSecret":true' <<<"${S3_SECRET_ENTRY_STRING}"; then
    check_pass "S3_SECRET_KEY is marked secret and its value is redacted"
else
    check_fail "S3_SECRET_KEY is not redacted: ${S3_SECRET_ENTRY_STRING:-<entry missing>}"
fi

DSN_ENTRY_STRING="$(printf '%s' "${SECRETS_JSON_STRING}" | grep -o '"name":"app.database.dsn"[^}]*' | head -1 || true)"
if [[ "" = "${DSN_ENTRY_STRING}" ]]; then
    check_pass "no app.database.dsn parameter is registered any more (the dead template that failed the unwired boot)"
else
    check_fail "the app.database.dsn parameter is back: ${DSN_ENTRY_STRING}"
fi

if grep -q 'tcp(' <<<"${SECRETS_JSON_STRING}"; then
    check_fail "a parameter assembles a readable connection string: $(printf '%s' "${SECRETS_JSON_STRING}" | grep -o '"name":"[^"]*"[^}]*tcp([^}]*' | head -1)"
else
    check_pass "no parameter assembles a readable connection string out of the integration keys"
fi

TITLE_ENTRY_STRING="$(printf '%s' "${SECRETS_JSON_STRING}" | grep -o '"name":"app.catalog_title"[^}]*' | head -1 || true)"
if grep -q 'MelodyExampleCatalog' <<<"${TITLE_ENTRY_STRING}" && grep -q '"isSecret":false' <<<"${TITLE_ENTRY_STRING}"; then
    check_pass "an ordinary parameter still prints in clear"
else
    check_fail "the ordinary parameter is not printed in clear: ${TITLE_ENTRY_STRING:-<entry missing>}"
fi

check_section_end "PARAMETER SECRETS" "${TAG_VALIDATE}" "e2e"

check_section_start "OPTIONAL ENV KEY" "${TAG_VALIDATE}" "e2e"

trap restore_example_env_local EXIT
move_example_env_local_aside

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . debug:parameters --format json 2>/dev/null"
OPTIONAL_DEFAULT_JSON_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | tr -d ' \n\t')"

REFRESH_DEFAULT_ENTRY_STRING="$(printf '%s' "${OPTIONAL_DEFAULT_JSON_STRING}" | grep -o '"name":"app.reporting.refresh_interval"[^}]*' | head -1 || true)"
if grep -q '"value":"5m"' <<<"${REFRESH_DEFAULT_ENTRY_STRING}"; then
    check_pass "the unset APP_REPORTING_REFRESH_INTERVAL falls back to the default parameter (5m)"
else
    check_fail "the fallback did not resolve to 5m: ${REFRESH_DEFAULT_ENTRY_STRING:-<entry missing>}"
fi

docker_compose_no_log exec -T "${E2E_SERVICE_NAME_STRING}" \
    bash -c "printf '%s\nAPP_REPORTING_EXPORT_ENDPOINT=\n' '${EXAMPLE_ENV_LOCAL_MARKER_STRING}' > ${EXAMPLE_ENV_LOCAL_PATH_STRING}" </dev/null

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . debug:parameters --format json 2>/dev/null"
OPTIONAL_BLANKED_JSON_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | tr -d ' \n\t')"

EXPORT_ENDPOINT_ENTRY_STRING="$(printf '%s' "${OPTIONAL_BLANKED_JSON_STRING}" | grep -o '"name":"app.reporting.export_endpoint"[^}]*' | head -1 || true)"
if grep -q '"value":""' <<<"${EXPORT_ENDPOINT_ENTRY_STRING}"; then
    check_pass "the empty-string fallback resolves to an empty value for a blanked key"
else
    check_fail "the empty fallback did not resolve to an empty value: ${EXPORT_ENDPOINT_ENTRY_STRING:-<entry missing>}"
fi

move_example_env_local_aside

docker_compose_no_log exec -T "${E2E_SERVICE_NAME_STRING}" \
    bash -c "printf '%s\nAPP_REPORTING_REFRESH_INTERVAL=90s\n' '${EXAMPLE_ENV_LOCAL_MARKER_STRING}' > ${EXAMPLE_ENV_LOCAL_PATH_STRING}" </dev/null

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . debug:parameters --format json 2>/dev/null"
OPTIONAL_OVERRIDE_JSON_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | tr -d ' \n\t')"

REFRESH_OVERRIDE_ENTRY_STRING="$(printf '%s' "${OPTIONAL_OVERRIDE_JSON_STRING}" | grep -o '"name":"app.reporting.refresh_interval"[^}]*' | head -1 || true)"
if grep -q '"value":"90s"' <<<"${REFRESH_OVERRIDE_ENTRY_STRING}"; then
    check_pass "a defined APP_REPORTING_REFRESH_INTERVAL wins over the fallback (90s)"
else
    check_fail "the defined key did not win over the fallback: ${REFRESH_OVERRIDE_ENTRY_STRING:-<entry missing>}"
fi

restore_example_env_local
trap - EXIT

check_section_end "OPTIONAL ENV KEY" "${TAG_VALIDATE}" "e2e"

check_section_start "V3 BOOT CONFIGURATION" "${TAG_VALIDATE}" "e2e"

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "WORK_DIRECTORY=/tmp/example-boot-e2e
    EMPTY_DIRECTORY=/tmp/example-boot-empty-e2e
    rm -rf \"\${WORK_DIRECTORY}\" \"\${EMPTY_DIRECTORY}\"
    mkdir -p \"\${WORK_DIRECTORY}\" \"\${EMPTY_DIRECTORY}\"
    if ! go build -o \"\${WORK_DIRECTORY}/example-boot\" . >/tmp/example-boot-build.log 2>&1; then
        echo build_failed=1
        cat /tmp/example-boot-build.log
        exit 0
    fi
    cp .env \"\${WORK_DIRECTORY}/.env\"
    cp -r public \"\${WORK_DIRECTORY}/public\"
    cp \"\${WORK_DIRECTORY}/example-boot\" \"\${EMPTY_DIRECTORY}/example-boot\"
    cp -r public \"\${EMPTY_DIRECTORY}/public\"
    : > \"\${EMPTY_DIRECTORY}/.env\"
    cd \"\${WORK_DIRECTORY}\" || exit 1
    ./example-boot --mode=cli app:info >/tmp/example-boot.log 2>&1
    echo \"mode_cli_exit=\$?\"
    ./example-boot --mode=bogus app:info >/tmp/example-boot.log 2>&1
    echo \"mode_bogus_exit=\$?\"
    if grep -q 'invalid mode: --mode is a runtime flag' /tmp/example-boot.log; then echo mode_bogus_named=1; else echo mode_bogus_named=0; fi
    printf 'MELODY_DEFAULT_MODE=cli\nMELODY_HTTP_ADDRESS=:18085\nAPP_JWT_SECRET=stack-chosen-signing-secret-of-its-own\n' > .env.local
    ./example-boot >/tmp/example-boot.log 2>&1
    echo \"default_cli_exit=\$?\"
    ./example-boot --mode=http >/tmp/example-boot-http.log 2>&1 &
    APP_PID=\$!
    READY=0
    for _ in \$(seq 1 150); do
        if wget -q -O /dev/null http://127.0.0.1:18085/health 2>/dev/null; then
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
    OWN_STATUS=\$(wget -q -S -O /dev/null --header=\"Authorization: Bearer \${OWN_TOKEN}\" http://127.0.0.1:18085/secure/me/ 2>&1 | sed -n 's/^ *HTTP\/[0-9.]* \([0-9]*\).*/\1/p' | head -1)
    COMMITTED_STATUS=\$(wget -q -S -O /dev/null --header=\"Authorization: Bearer \${COMMITTED_TOKEN}\" http://127.0.0.1:18085/secure/me/ 2>&1 | sed -n 's/^ *HTTP\/[0-9.]* \([0-9]*\).*/\1/p' | head -1)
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
    ./example-boot app:info >/tmp/example-boot.log 2>&1
    echo \"empty_env_name_exit=\$?\"
    if grep -q 'environment may not be empty' /tmp/example-boot.log; then echo empty_env_name_named=1; else echo empty_env_name_named=0; fi
    printf 'APP_CATALOG_TITLE=50%%%%\n' > .env.local
    ./example-boot app:info 2>/dev/null | grep -o 'catalog_report: [^:]*' | sed 's/^/percent_/'
    printf 'APP_CATALOG_TITLE=%%env(A))%%\n' > .env.local
    ./example-boot app:info >/tmp/example-boot.log 2>&1
    echo \"malformed_exit=\$?\"
    if grep -q 'malformed environment placeholder' /tmp/example-boot.log; then echo malformed_named=1; else echo malformed_named=0; fi
    rm -f .env.local
    rm -f var/log/dev.log
    MYSQL_HOST=nope ./example-boot debug:parameters --format=json 2>/dev/null | tr -d ' \n\t' | grep -o '\"name\":\"MYSQL_HOST\"[^}]*' | head -1 | sed 's/^/process_env_parameter=/'
    if grep -q 'process environment variable is ignored.*\"environmentVariable\":\"MYSQL_HOST\"' var/log/dev.log 2>/dev/null; then echo process_env_warned=1; else echo process_env_warned=0; fi
    printf 'MELODY_ENV=prod\n' > .env.local
    ./example-boot debug:router --limit=1 >/tmp/example-boot.log 2>&1
    echo \"prod_committed_encrypt_exit=\$?\"
    if grep -q 'APP_ENCRYPT_KEYS holds the development value' /tmp/example-boot.log; then echo prod_committed_encrypt_named=1; else echo prod_committed_encrypt_named=0; fi
    if grep -q 'melody-example-cipher-key' /tmp/example-boot.log; then echo prod_committed_encrypt_leaked=1; else echo prod_committed_encrypt_leaked=0; fi
    printf 'MELODY_ENV=prod\nAPP_ENCRYPT_KEYS=stack-1:stack-chosen-production-key-32by\nAPP_ENCRYPT_CURRENT_KEY=stack-1\n' > .env.local
    ./example-boot debug:router --limit=1 >/tmp/example-boot.log 2>&1
    echo \"prod_committed_jwt_exit=\$?\"
    if grep -q 'APP_JWT_SECRET holds the development value' /tmp/example-boot.log; then echo prod_committed_jwt_named=1; else echo prod_committed_jwt_named=0; fi
    if grep -q 'melody-example-signing-secret' /tmp/example-boot.log; then echo prod_committed_jwt_leaked=1; else echo prod_committed_jwt_leaked=0; fi
    printf 'MELODY_ENV=prod\nAPP_ENCRYPT_KEYS=stack-1:stack-chosen-production-key-32by\nAPP_ENCRYPT_CURRENT_KEY=stack-1\nAPP_JWT_SECRET=stack-chosen-signing-secret-of-its-own\nAPP_INTERNAL_AUTH_SECRET=stack-chosen-internal-secret-of-its-own\n' > .env.local
    ./example-boot debug:container >/tmp/example-boot.log 2>&1
    echo \"prod_debug_container_exit=\$?\"
    if grep -q 'cli command not found' /tmp/example-boot.log; then echo prod_debug_container_named=1; else echo prod_debug_container_named=0; fi
    ./example-boot debug:router --limit=1 >/tmp/example-boot.log 2>&1
    echo \"prod_debug_router_exit=\$?\"
    printf 'MYSQL_DATABASE=nope\n' > .env.local
    timeout 60 ./example-boot product:list >/tmp/example-boot.log 2>&1
    echo \"missing_database_exit=\$?\"
    if grep -q 'the catalogue database at mysql:3306/nope could not be opened' /tmp/example-boot.log; then echo missing_database_emergency=1; else echo missing_database_emergency=0; fi
    if grep -q '^melody: exiting with code 1 after unrecovered error: the catalogue database' /tmp/example-boot.log; then echo missing_database_certified=1; else echo missing_database_certified=0; fi
    if grep -q 'goroutine 1 \[running\]' /tmp/example-boot.log; then echo missing_database_dumped=1; else echo missing_database_dumped=0; fi
    rm -f .env.local
    printf 'PGSQL_DATABASE=nope\nMELODY_HTTP_ADDRESS=:18085\n' > .env.local
    rm -rf var/log
    ./example-boot --mode=http >/tmp/example-boot-http.log 2>&1 &
    APP_PID=\$!
    READY=0
    for _ in \$(seq 1 150); do
        if wget -q -O /dev/null http://127.0.0.1:18085/health 2>/dev/null; then
            READY=1
            break
        fi
        if ! kill -0 \${APP_PID} 2>/dev/null; then
            break
        fi
        sleep 0.2
    done
    echo \"archive_http_ready=\${READY}\"
    COOKIE=\$(wget -q -S -O /dev/null --header='Content-Type: application/json' --post-data='{\"username\":\"editor\",\"password\":\"editor\"}' --header='Accept: application/json' http://127.0.0.1:18085/login/ 2>&1 | sed -n 's/^ *Set-Cookie: *\([^;]*\).*/\1/p' | head -1)
    wget -q -O /dev/null --header \"Cookie: \${COOKIE}\" --header 'Accept: application/json' --header 'X-Request-Id: claimed-by-the-e2e-client' http://127.0.0.1:18085/reports/api/history/ 2>/dev/null
    SESSION_EXPIRES_AT=\$(grep -o '\"expiresAt\":[0-9]*' var/session/session.json 2>/dev/null | head -1 | cut -d: -f2)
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
    for _ in \$(seq 1 150); do
        wget -q -O /dev/null http://127.0.0.1:18085/health 2>/dev/null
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
    printf 'REDIS_ADDRESS=\nMELODY_HTTP_ADDRESS=:18085\n' > .env.local
    ./example-boot --mode=http >/tmp/example-boot-http.log 2>&1 &
    APP_PID=\$!
    READY=0
    for _ in \$(seq 1 150); do
        if wget -q -O /dev/null http://127.0.0.1:18085/health 2>/dev/null; then
            READY=1
            break
        fi
        if ! kill -0 \${APP_PID} 2>/dev/null; then
            break
        fi
        sleep 0.2
    done
    echo \"no_redis_ready=\${READY}\"
    REFUSED_COUNT=0
    LAST_STATUS=none
    for _ in \$(seq 1 31); do
        LAST_STATUS=\$(wget -q -S -O /dev/null --header='Content-Type: application/json' --post-data='{\"username\":\"user\",\"password\":\"wrong\"}' --header='Accept: application/json' http://127.0.0.1:18085/login/ 2>&1 | sed -n 's/^ *HTTP\/[0-9.]* \([0-9]*\).*/\1/p' | tail -1)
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
    ./example-boot --mode=http >/tmp/example-boot.log 2>&1
    echo \"empty_dotenv_http_exit=\$?\"
    if grep -q 'could not resolve the config parameters' /tmp/example-boot.log; then echo empty_dotenv_http_named=1; else echo empty_dotenv_http_named=0; fi
    ./example-boot app:info >/tmp/example-boot.log 2>&1
    echo \"empty_dotenv_cli_exit=\$?\"
    if grep -q 'no environment keys were loaded from the .env artifacts' /tmp/example-boot.log; then echo empty_dotenv_cli_warned=1; else echo empty_dotenv_cli_warned=0; fi
    rm -rf \"\${WORK_DIRECTORY}\" \"\${EMPTY_DIRECTORY}\" /tmp/example-boot.log /tmp/example-boot-http.log /tmp/example-boot-build.log"
BOOT_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

printf '%s\n' "${BOOT_OUTPUT_STRING}"

boot_output_has() {
    grep -qx "${1}" <<<"${BOOT_OUTPUT_STRING}"
}

boot_output_value() {
    printf '%s' "${BOOT_OUTPUT_STRING}" | grep -o "^${1}=.*" | head -1 || true
}

if boot_output_has 'build_failed=1'; then
    check_fail "the example did not build, so the boot configuration was not exercised"
else
    if boot_output_has 'mode_cli_exit=0'; then
        check_pass "--mode=cli ahead of the command runs app:info and exits zero"
    else
        check_fail "--mode=cli app:info did not exit zero ($(boot_output_value mode_cli_exit))"
    fi

    if boot_output_has 'mode_bogus_exit=1' && boot_output_has 'mode_bogus_named=1'; then
        check_pass "--mode=bogus is refused at boot, exit 1, with the diagnostic naming the runtime flag"
    else
        check_fail "--mode=bogus was not refused with the runtime flag's diagnostic ($(boot_output_value mode_bogus_exit) $(boot_output_value mode_bogus_named))"
    fi

    if boot_output_has 'default_cli_exit=0' && boot_output_has 'mode_http_ready=1'; then
        check_pass "--mode=http serves /health over a configured cli default, where the bare binary exits after its usage"
    else
        check_fail "--mode=http did not serve over a cli default ($(boot_output_value default_cli_exit) $(boot_output_value mode_http_ready))"
    fi

    if boot_output_has 'jwt_own_status=200' && boot_output_has 'jwt_committed_status=401'; then
        check_pass "with APP_JWT_SECRET of its own the token firewall serves its own token (200) and refuses one signed with the committed development secret (401)"
    else
        check_fail "the token firewall did not verify with the configured secret ($(boot_output_value jwt_own_status) $(boot_output_value jwt_committed_status))"
    fi

    if boot_output_has 'empty_dotenv_http_exit=1' && boot_output_has 'empty_dotenv_http_named=1'; then
        check_pass "an empty .env refuses the http boot, exit 1, on the config parameters it cannot resolve"
    else
        check_fail "an empty .env did not refuse the http boot on its parameters ($(boot_output_value empty_dotenv_http_exit) $(boot_output_value empty_dotenv_http_named))"
    fi

    if boot_output_has 'empty_dotenv_cli_exit=1' && boot_output_has 'empty_dotenv_cli_warned=1'; then
        check_pass "an empty .env refuses a console command as well, warning that no key was loaded from the .env artifacts"
    else
        check_fail "an empty .env did not refuse the console command with the no-keys warning ($(boot_output_value empty_dotenv_cli_exit) $(boot_output_value empty_dotenv_cli_warned))"
    fi

    if boot_output_has 'env_dev_catalog_report: FromEnvDev'; then
        check_pass ".env.dev overrides .env under MELODY_ENV=dev (catalog_report FromEnvDev)"
    else
        check_fail ".env.dev did not override .env ($(boot_output_value env_dev_catalog_report))"
    fi

    if boot_output_has 'env_dev_local_catalog_report: FromEnvDevLocal'; then
        check_pass ".env.dev.local overrides .env.dev (catalog_report FromEnvDevLocal)"
    else
        check_fail ".env.dev.local did not override .env.dev ($(boot_output_value env_dev_local_catalog_report))"
    fi

    if boot_output_has 'empty_env_name_exit=1' && boot_output_has 'empty_env_name_named=1'; then
        check_pass "an empty MELODY_ENV is refused at boot, naming the empty environment"
    else
        check_fail "an empty MELODY_ENV was not refused ($(boot_output_value empty_env_name_exit) $(boot_output_value empty_env_name_named))"
    fi

    if boot_output_has 'percent_catalog_report: 50%'; then
        check_pass "%% in a .env value resolves to one literal percent sign (catalog_report 50%)"
    else
        check_fail "%% did not resolve to a literal percent sign ($(boot_output_value percent_catalog_report))"
    fi

    if boot_output_has 'malformed_exit=1' && boot_output_has 'malformed_named=1'; then
        check_pass "a malformed %env( placeholder refuses the boot, naming the malformed placeholder"
    else
        check_fail "a malformed %env( placeholder was not refused ($(boot_output_value malformed_exit) $(boot_output_value malformed_named))"
    fi

    if boot_output_has 'process_env_warned=1'; then
        check_pass "a process environment variable shadowing a .env key is logged as ignored, naming MYSQL_HOST"
    else
        check_fail "the ignored process environment variable was not logged ($(boot_output_value process_env_warned))"
    fi

    if grep -q '"value":"mysql"' <<<"$(boot_output_value process_env_parameter)"; then
        check_pass "MYSQL_HOST keeps the .env value (mysql) while the process environment says nope"
    else
        check_fail "MYSQL_HOST did not keep the .env value ($(boot_output_value process_env_parameter))"
    fi

    if boot_output_has 'prod_committed_encrypt_exit=1' && boot_output_has 'prod_committed_encrypt_named=1' && boot_output_has 'prod_committed_encrypt_leaked=0' && boot_output_has 'prod_committed_jwt_exit=1' && boot_output_has 'prod_committed_jwt_named=1' && boot_output_has 'prod_committed_jwt_leaked=0'; then
        check_pass "under MELODY_ENV=prod a committed APP_ENCRYPT_KEYS and then a committed APP_JWT_SECRET refuse the boot by name (exit 1), with no byte of the value in the record"
    else
        check_fail "a production boot did not refuse the committed credentials by name ($(boot_output_value prod_committed_encrypt_exit) $(boot_output_value prod_committed_encrypt_named) $(boot_output_value prod_committed_encrypt_leaked) $(boot_output_value prod_committed_jwt_exit) $(boot_output_value prod_committed_jwt_named) $(boot_output_value prod_committed_jwt_leaked))"
    fi

    if boot_output_has 'prod_debug_container_exit=2' && boot_output_has 'prod_debug_container_named=1' && boot_output_has 'prod_debug_router_exit=0'; then
        check_pass "under MELODY_ENV=prod debug:container is not a command (exit 2) while debug:router still answers"
    else
        check_fail "the debug family was not filtered outside development ($(boot_output_value prod_debug_container_exit) $(boot_output_value prod_debug_container_named) $(boot_output_value prod_debug_router_exit))"
    fi

    if boot_output_has 'missing_database_exit=1' && boot_output_has 'missing_database_emergency=1' && boot_output_has 'missing_database_certified=1' && boot_output_has 'missing_database_dumped=0'; then
        check_pass "a catalogue that cannot be opened refuses the first command that reads it with exit 1, naming the database and its location, and the exit line, no goroutine dump"
    else
        check_fail "the refused catalogue did not end in a recorded exit ($(boot_output_value missing_database_exit) $(boot_output_value missing_database_emergency) $(boot_output_value missing_database_certified) $(boot_output_value missing_database_dumped))"
    fi

    if boot_output_has 'archive_http_ready=1' && boot_output_has 'archive_answered_500=1' && boot_output_has 'archive_error_records=1' && boot_output_has 'archive_cause_named=1'; then
        check_pass "an archive that cannot be opened answers 500 with exactly one server error record, its cause chain naming the missing database"
    else
        check_fail "the 500 was not journaled once with its cause ($(boot_output_value archive_http_ready) $(boot_output_value archive_answered_500) $(boot_output_value archive_error_records) $(boot_output_value archive_cause_named))"
    fi

    if boot_output_has 'archive_answered_500=1' && boot_output_has 'archive_claim_journaled=0'; then
        check_pass "the journal carries the minted request id, never the X-Request-Id the client claimed"
    else
        check_fail "the client's claimed request id reached the journal ($(boot_output_value archive_claim_journaled))"
    fi

    if boot_output_has 'hup_reopened=1' && boot_output_has 'hup_rotated_unchanged=1' && boot_output_has 'hup_alive=1'; then
        check_pass "SIGHUP reopens the journal after a rename: a fresh file takes the next request, the renamed one stops growing, the process lives"
    else
        check_fail "SIGHUP did not reopen the journal ($(boot_output_value hup_reopened) $(boot_output_value hup_rotated_unchanged) $(boot_output_value hup_alive))"
    fi

    SESSION_SECONDS_LEFT_STRING="$(boot_output_value session_seconds_left | sed 's/^session_seconds_left=//')"
    if [[ "${SESSION_SECONDS_LEFT_STRING}" =~ ^[0-9]+$ ]] && [[ 86000 -lt "${SESSION_SECONDS_LEFT_STRING}" ]] && [[ 86401 -gt "${SESSION_SECONDS_LEFT_STRING}" ]] && boot_output_has 'unbounded_ttl_warnings=0'; then
        check_pass "the signed-in session is kept in var/session/session.json and expires a day after its request (${SESSION_SECONDS_LEFT_STRING}s left), with no unbounded-ttl warning at boot"
    else
        check_fail "the session file does not carry the day's expiry ($(boot_output_value session_seconds_left) $(boot_output_value unbounded_ttl_warnings))"
    fi

    if boot_output_has 'no_redis_ready=1' && boot_output_has 'no_redis_login_refused=30' && boot_output_has 'no_redis_login_last=429'; then
        check_pass "without redis the sign-in is throttled in process: thirty wrong passwords answered 401 and the thirty-first 429"
    else
        check_fail "the sign-in is not throttled without redis ($(boot_output_value no_redis_ready) $(boot_output_value no_redis_login_refused) $(boot_output_value no_redis_login_last))"
    fi
fi

check_section_end "V3 BOOT CONFIGURATION" "${TAG_VALIDATE}" "e2e"

check_section_start "V3 LOGIN FAILURE JOURNAL" "${TAG_VALIDATE}" "e2e"

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "LOG_PATH=var/log/dev.log
    USER_AGENT=e2e-login-failure-\$\$-\$(date +%s%N)
    wget -q -O /dev/null -U \"\${USER_AGENT}\" --header 'Accept: application/json' --header 'Content-Type: application/json' --post-data '{\"username\":\"e2e-login-failure-probe\",\"password\":\"e2e-wrong-password\"}' http://127.0.0.1:8080/login 2>/tmp/example-login-failure.log
    grep -o 'HTTP/[0-9.]* [0-9]*' /tmp/example-login-failure.log | tail -1 | sed 's/^.* /response_status=/'
    REQUEST_ID=''
    for _ in \$(seq 1 50); do
        REQUEST_ID=\$(tail -n 4000 \"\${LOG_PATH}\" | grep '\"message\":\"request completed\"' | grep \"\\\"userAgent\\\":\\\"\${USER_AGENT}\\\"\" | grep -o '\"requestId\":\"[^\"]*\"' | tail -1 | sed 's/^\"requestId\":\"//; s/\"\$//')
        if [ -n \"\${REQUEST_ID}\" ] && tail -n 4000 \"\${LOG_PATH}\" | grep '\"message\":\"security login failure\"' | grep -q \"\${REQUEST_ID}\"; then
            break
        fi
        sleep 0.2
    done
    echo \"access_request_id=\${REQUEST_ID}\"
    if [ -n \"\${REQUEST_ID}\" ]; then
        tail -n 4000 \"\${LOG_PATH}\" | grep '\"message\":\"security login failure\"' | grep \"\${REQUEST_ID}\" | tail -1 | sed 's/^/journal_line=/'
    fi
    rm -f /tmp/example-login-failure.log"
LOGIN_FAILURE_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

printf '%s\n' "${LOGIN_FAILURE_OUTPUT_STRING}"

LOGIN_FAILURE_REQUEST_ID_STRING="$(printf '%s' "${LOGIN_FAILURE_OUTPUT_STRING}" | grep -o '^access_request_id=.*' | head -1 | sed 's/^access_request_id=//' || true)"
LOGIN_FAILURE_JOURNAL_LINE_STRING="$(printf '%s' "${LOGIN_FAILURE_OUTPUT_STRING}" | grep -o '^journal_line=.*' | head -1 | sed 's/^journal_line=//' || true)"

if grep -qx 'response_status=401' <<<"${LOGIN_FAILURE_OUTPUT_STRING}" && [[ "" != "${LOGIN_FAILURE_REQUEST_ID_STRING}" ]] && [[ "" != "${LOGIN_FAILURE_JOURNAL_LINE_STRING}" ]]; then
    check_pass "a refused password on /login answered 401 and wrote a security login failure line under the request id its access line carries"
else
    check_fail "a refused password left no security login failure line for its request ($(printf '%s' "${LOGIN_FAILURE_OUTPUT_STRING}" | tr '\n' ' '))"
fi

if [[ "" != "${LOGIN_FAILURE_JOURNAL_LINE_STRING}" ]] \
    && grep -q '"path":"/login"' <<<"${LOGIN_FAILURE_JOURNAL_LINE_STRING}" \
    && ! grep -q 'e2e-wrong-password\|e2e-login-failure-probe' <<<"${LOGIN_FAILURE_JOURNAL_LINE_STRING}"; then
    check_pass "the journal line names the login path and neither credential that was tried"
else
    check_fail "the journal line does not name the login path or names a credential (${LOGIN_FAILURE_JOURNAL_LINE_STRING:-<none>})"
fi

check_section_end "V3 LOGIN FAILURE JOURNAL" "${TAG_VALIDATE}" "e2e"

check_section_start "V3 DEBUG COMMANDS" "${TAG_VALIDATE}" "e2e"

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . debug:version 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
if grep -q 'MELODY: v' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v3 debug:version reports the framework version"
else
    check_fail "v3 debug:version did not report the framework version (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run -ldflags '-X main.applicationVersion=e2e-2026.09.29' . debug:version --format=json 2>/dev/null | tr -d ' \n\t' | grep -o '\"version\":{\"application\":\"[^\"]*\",\"melody\":\"[^\"]*\"' | head -1 | sed 's/^/stamped=/'
    go run . debug:version --format=json 2>/dev/null | tr -d ' \n\t' | grep -o '\"version\":{\"application\":\"[^\"]*\"' | head -1 | sed 's/^/unstamped=/'"
V3_APPLICATION_VERSION_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
if grep -qx 'stamped="version":{"application":"e2e-2026.09.29","melody":"v3[^"]*"' <<<"${V3_APPLICATION_VERSION_STRING}" \
    && grep -qx 'unstamped="version":{"application":"dev"' <<<"${V3_APPLICATION_VERSION_STRING}"; then
    check_pass "the example reports the version its build stamped through -ldflags, and dev when none was stamped, beside melody's"
else
    check_fail "the example's own version did not follow its build (${V3_APPLICATION_VERSION_STRING:-<empty>})"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "wget -q -O - \"\${EXAMPLE_BASE_URL}/health\" 2>/dev/null | tr -d ' \n\t' | grep -o '\"version\":\"[^\"]*\"' | head -1 | sed 's/^/serving=/'"
V3_SERVING_VERSION_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
if grep -qx 'serving="version":"dev-stack"' <<<"${V3_SERVING_VERSION_STRING}"; then
    check_pass "the supervised example's /health reports the version its serving build was stamped with"
else
    check_fail "the supervised example's /health did not report the stamped serving version dev-stack (${V3_SERVING_VERSION_STRING:-<empty>}) — a dev container created before the stamp needs ./dc up -d dev"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . debug:events --format=json 2>/dev/null"
V3_EVENTS_JSON_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | tr -d ' \n\t')"
if grep -q '"command":"debug:events"' <<<"${V3_EVENTS_JSON_STRING}"; then
    check_pass "v3 debug:events answers its json envelope"
else
    check_fail "v3 debug:events did not answer its envelope (${V3_EVENTS_JSON_STRING:-<empty>})"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . debug:middleware 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
V3_MIDDLEWARE_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
if grep -q 'static' <<<"${V3_MIDDLEWARE_OUTPUT_STRING}"; then
    check_pass "v3 debug:middleware lists the static middleware of the example's pipeline"
else
    check_fail "v3 debug:middleware did not list the pipeline (${V3_MIDDLEWARE_OUTPUT_STRING:-<empty>})"
fi

if grep -q 'priority' <<<"${V3_MIDDLEWARE_OUTPUT_STRING}" && grep -q 'reason' <<<"${V3_MIDDLEWARE_OUTPUT_STRING}"; then
    check_pass "v3 debug:middleware describes the pipeline rather than building it"
else
    check_fail "v3 debug:middleware did not carry the description columns (${V3_MIDDLEWARE_OUTPUT_STRING:-<empty>})"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . debug:container --limit=0 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
V3_CONTAINER_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
if grep -q 'service.example.product.repository' <<<"${V3_CONTAINER_OUTPUT_STRING}"; then
    check_pass "v3 debug:container lists the example's registered services"
else
    check_fail "v3 debug:container did not list the example services (${V3_CONTAINER_OUTPUT_STRING:-<empty>})"
fi

if grep -q 'service-example-reporting-request-trail' <<<"${V3_CONTAINER_OUTPUT_STRING}"; then
    check_pass "v3 debug:container lists the request-scoped report trail"
else
    check_fail "v3 debug:container does not list the scoped report trail (${V3_CONTAINER_OUTPUT_STRING:-<empty>})"
fi

if grep -q 'service.example.product.repository *| registered' <<<"${V3_CONTAINER_OUTPUT_STRING}"; then
    check_pass "v3 debug:container ran no provider for the listing"
else
    check_fail "v3 debug:container built a service it only had to list (${V3_CONTAINER_OUTPUT_STRING:-<empty>})"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . debug:container --limit=0 >/dev/null 2>&1; echo status=\$?"
if grep -q 'status=0' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v3 debug:container exits zero when it only describes"
else
    check_fail "v3 debug:container did not exit zero while describing (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . debug:container --build --limit=0 --format=json 2>/dev/null"
V3_CONTAINER_BUILD_JSON_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | tr -d ' \n\t')"
if grep -q '"code":"debug.buildFailed"' <<<"${V3_CONTAINER_BUILD_JSON_STRING}" && grep -q 'service-example-reporting-request-trail' <<<"${V3_CONTAINER_BUILD_JSON_STRING}"; then
    check_pass "v3 debug:container --build reports its failures on the envelope, naming them"
else
    check_fail "v3 debug:container --build did not report the sweep failure (${V3_CONTAINER_BUILD_JSON_STRING:-<empty>})"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . debug:container --build --limit=0 >/dev/null 2>&1; echo status=\$?"
if grep -q 'status=1' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v3 debug:container --build fails a deployment gate on a service that does not resolve"
else
    check_fail "v3 debug:container --build did not fail the gate (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . debug:router --limit=3 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
if grep -q 'priority' <<<"${RUN_IN_DEV_OUTPUT_STRING}" && grep -q 'order' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v3 debug:router reports the priority and the registration order"
else
    check_fail "v3 debug:router did not report the discriminators (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

if grep -q 'TEARDOWN (DEPENDENCY WAVES)' <<<"${V3_CONTAINER_OUTPUT_STRING}"; then
    check_pass "v3 debug:container prints the armed teardown plan in dependency waves"
else
    check_fail "v3 debug:container printed no teardown plan in waves (${V3_CONTAINER_OUTPUT_STRING:-<empty>})"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . debug:container --limit=0 --format=json 2>/dev/null"
V3_CONTAINER_JSON_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | tr -d ' \n\t')"
V3_HUB_TEARDOWN_STRING="$(printf '%s' "${V3_CONTAINER_JSON_STRING}" | grep -o '"name":"service.example.catalog.notification.hub"[^}]*}[^}]*}' | head -1 || true)"
V3_LOGGER_TEARDOWN_STRING="$(printf '%s' "${V3_CONTAINER_JSON_STRING}" | grep -o '"name":"service.logger"[^}]*}[^}]*}' | head -1 || true)"
if grep -q '"wave":0,"node":"service:service.example.catalog.notification.hub","closedBefore":\["service:service.logger"\]' <<<"${V3_HUB_TEARDOWN_STRING}" \
    && grep -q '"ordering":"proved"' <<<"${V3_HUB_TEARDOWN_STRING}" \
    && grep -q '"wave":1,' <<<"${V3_LOGGER_TEARDOWN_STRING}" \
    && grep -q '"closedAfter":\["service:service.example.catalog.notification.hub"\]' <<<"${V3_LOGGER_TEARDOWN_STRING}"; then
    check_pass "v3 teardown plan: the notification hub closes in wave 0 before the logger in wave 1, the edge proved on both ends"
else
    check_fail "v3 teardown plan does not order the hub before the logger (hub ${V3_HUB_TEARDOWN_STRING:-<missing>}; logger ${V3_LOGGER_TEARDOWN_STRING:-<missing>})"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . debug:middleware --format=json 2>/dev/null"
V3_MIDDLEWARE_ORDER_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | tr -d ' \n\t' | grep -o 'NewMetricsMiddleware\|CompressionMiddleware\|NewTimingMiddleware\|NewCatalogJournalFlushMiddleware\|NewTracingMiddleware' | tr '\n' ',' || true)"
if [[ "NewMetricsMiddleware,CompressionMiddleware,NewTimingMiddleware,NewCatalogJournalFlushMiddleware,NewTracingMiddleware," == "${V3_MIDDLEWARE_ORDER_STRING}" ]]; then
    check_pass "v3 debug:middleware lists metrics, compression, timing, the journal flush and tracing in the order the example registers them"
else
    check_fail "v3 debug:middleware lists the example's middlewares out of order: ${V3_MIDDLEWARE_ORDER_STRING:-<none>}"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . melody:routes:manifest --zone frontend 2>/dev/null | grep -c '\"pattern\": \"/health\"'; go run . melody:routes:manifest --zone public 2>/dev/null | grep -c '\"pattern\": \"/health\"'"
V3_MANIFEST_COUNTS_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | tr '\n' ',')"
if [[ "0,1" == "${V3_MANIFEST_COUNTS_STRING%,}" ]]; then
    check_pass "melody:routes:manifest --zone frontend leaves out /health, which --zone public carries"
else
    check_fail "the manifest zones did not filter /health (frontend,public counts: ${V3_MANIFEST_COUNTS_STRING:-<none>})"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "PATTERNS=\$(go run . debug:router --format=json 2>/dev/null | tr -d ' \n\t' | grep -o '\"pattern\":\"[^\"]*\"')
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
ROUTER_FLAGS_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

router_flags_value() {
    printf '%s' "${ROUTER_FLAGS_OUTPUT_STRING}" | grep -o "^${1}=.*" | head -1 | cut -d= -f2- || true
}

if [[ -n "$(router_flags_value asc_last)" ]] && [[ "$(router_flags_value asc_first)" != "$(router_flags_value asc_last)" ]] && [[ "$(router_flags_value asc_last)" == "$(router_flags_value desc_first)" ]]; then
    check_pass "debug:router --order=desc opens on the route the ascending listing closes on ($(router_flags_value desc_first))"
else
    check_fail "debug:router --order=desc did not reverse the listing (asc $(router_flags_value asc_first)..$(router_flags_value asc_last), desc first $(router_flags_value desc_first))"
fi

if [[ -n "$(router_flags_value asc_second)" ]] && [[ "$(router_flags_value asc_second)," == "$(router_flags_value window)" ]]; then
    check_pass "debug:router --offset=1 --limit=1 answers exactly the second route of the listing"
else
    check_fail "debug:router --offset=1 --limit=1 did not answer the second route alone (second $(router_flags_value asc_second), window $(router_flags_value window))"
fi

if [[ "0" != "$(router_flags_value negative_limit_exit)" ]] && [[ "1" == "$(router_flags_value negative_limit_named)" ]] && [[ "0" != "$(router_flags_value bogus_format_exit)" ]] && [[ "1" == "$(router_flags_value bogus_format_named)" ]]; then
    check_pass "debug:router refuses --limit=-1 and --format=bogus with a non-zero exit, each naming the refused value"
else
    check_fail "the flag validators did not refuse (limit $(router_flags_value negative_limit_exit)/$(router_flags_value negative_limit_named), format $(router_flags_value bogus_format_exit)/$(router_flags_value bogus_format_named))"
fi

if [[ 1 -lt "$(router_flags_value pretty_lines)" ]] && [[ -n "$(router_flags_value json_data)" ]] && [[ "$(router_flags_value json_data)" == "$(router_flags_value pretty_data)" ]]; then
    check_pass "--format=json-pretty spreads the same document over $(router_flags_value pretty_lines) lines"
else
    check_fail "--format=json-pretty is not the json document indented ($(router_flags_value pretty_lines) lines, data $(router_flags_value json_data) vs $(router_flags_value pretty_data))"
fi

if [[ "1" == "$(router_flags_value verbose_columns)" ]] && [[ "0" == "$(router_flags_value plain_columns)" ]]; then
    check_pass "debug:router --verbose adds the requirements, defaults and attributes columns the plain table leaves out"
else
    check_fail "debug:router --verbose did not add the detail columns (verbose $(router_flags_value verbose_columns), plain $(router_flags_value plain_columns))"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "EXCLUDED=\$(grep '^MELODY_STATIC_EXCLUDED_PATHS=' .env | cut -d= -f2-)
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
STATIC_EXCLUSION_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
STATIC_EXCLUSION_ROUTES_STRING="$(printf '%s' "${STATIC_EXCLUSION_STRING}" | grep -o '^routes=.*' | cut -d= -f2- || true)"
STATIC_EXCLUSION_UNCOVERED_STRING="$(printf '%s' "${STATIC_EXCLUSION_STRING}" | grep -o '^uncovered=.*' | cut -d= -f2- || true)"
if [[ "${STATIC_EXCLUSION_ROUTES_STRING:-0}" -gt 40 ]] && [[ -z "${STATIC_EXCLUSION_UNCOVERED_STRING}" ]] && grep -qx 'uncovered=' <<<"${STATIC_EXCLUSION_STRING}"; then
    check_pass "every one of the ${STATIC_EXCLUSION_ROUTES_STRING} doors debug:router lists, each locale of the greeting expanded, is claimed by MELODY_STATIC_EXCLUDED_PATHS"
else
    check_fail "MELODY_STATIC_EXCLUDED_PATHS leaves doors a file under public/ could shadow (routes ${STATIC_EXCLUSION_ROUTES_STRING:-<none>}, uncovered ${STATIC_EXCLUSION_UNCOVERED_STRING:-<none>}): ${STATIC_EXCLUSION_STRING:0:400}"
fi

if grep -qF 'serviceType\":\"*http.RequestContext' <<<"${V3_CONTAINER_BUILD_JSON_STRING}" \
    && ! grep -qE '(trace|stack|panicStack)(\\)?":' <<<"${V3_CONTAINER_BUILD_JSON_STRING}"; then
    check_pass "debug:container --build names the unresolved type in the failure's context and carries no stack or trace"
else
    check_fail "the --build failure context did not name the type or carried a stack (${V3_CONTAINER_BUILD_JSON_STRING:-<empty>})"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . debug:events --format=json --verbose 2>/dev/null"
V3_EVENTS_VERBOSE_JSON_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | tr -d '\n\t')"
if grep -q '"eventName":"kernel.request","order":[0-9]*,"priority":-*[0-9]*,"required":true,[^}]*registerRequiredRequestContextListener' <<<"${V3_EVENTS_VERBOSE_JSON_STRING// /}" \
    && grep -q 'security access control listener' <<<"$(grep -o '"servingProcessListeners": *\[.*' <<<"${V3_EVENTS_VERBOSE_JSON_STRING}")"; then
    check_pass "debug:events lists the example's required kernel.request listener and names the access control listener as the serving process's"
else
    check_fail "debug:events did not carry the required listener and the serving process's listeners (${V3_EVENTS_VERBOSE_JSON_STRING:-<empty>})"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . debug:middleware --build --format=json 2>/dev/null; echo \"status=\$?\""
V3_MIDDLEWARE_BUILD_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | tr -d ' \n\t')"
V3_MIDDLEWARE_BUILT_INTEGER="$(printf '%s' "${V3_MIDDLEWARE_BUILD_STRING}" | { grep -o '"status":"built"' || true; } | wc -l | tr -d ' ')"
V3_MIDDLEWARE_TOTAL_STRING="$(printf '%s' "${V3_MIDDLEWARE_BUILD_STRING}" | grep -o '"total":[0-9]*' | head -1 | cut -d: -f2 || true)"
if grep -q 'status=0$' <<<"${V3_MIDDLEWARE_BUILD_STRING}" && [[ 0 -lt "${V3_MIDDLEWARE_BUILT_INTEGER}" ]] && [[ "${V3_MIDDLEWARE_TOTAL_STRING}" == "${V3_MIDDLEWARE_BUILT_INTEGER}" ]]; then
    check_pass "debug:middleware --build exits zero with all ${V3_MIDDLEWARE_BUILT_INTEGER} entries of the chain built"
else
    check_fail "debug:middleware --build did not build the whole chain (built ${V3_MIDDLEWARE_BUILT_INTEGER} of ${V3_MIDDLEWARE_TOTAL_STRING:-?}: ${V3_MIDDLEWARE_BUILD_STRING:-<empty>})"
fi

check_section_end "V3 DEBUG COMMANDS" "${TAG_VALIDATE}" "e2e"

check_section_start "V3 DATABASE MIGRATIONS" "${TAG_VALIDATE}" "e2e"

V3_EXAMPLE_TABLE_COUNT_STATEMENT_STRING="SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = 'melody_example_v3' AND table_name IN ('melody_example_v3_category', 'melody_example_v3_currency', 'melody_example_v3_product', 'melody_example_v3_user', 'melody_example_v3_user_session', 'melody_example_v3_identifier_sequence', 'melody_example_v3_catalog_journal', 'melody_example_v3_two_factor')"

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . db:init >/dev/null 2>&1; echo status=\$?"
if grep -q 'status=0' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v3 db:init is idempotent over the existing bookkeeping tables"
else
    check_fail "v3 db:init failed (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . db:migrate >/dev/null 2>&1; echo status=\$?"
if grep -q 'status=0' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v3 db:migrate answers success over the set the composition root already applied"
else
    check_fail "v3 db:migrate failed (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . db:status 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
V3_STATUS_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

if grep -q '0 pending' <<<"${V3_STATUS_OUTPUT_STRING}" && grep -q '20260907000001' <<<"${V3_STATUS_OUTPUT_STRING}"; then
    check_pass "v3 db:status reports the applied set by name with nothing pending"
else
    check_fail "v3 db:status does not report the applied set (${V3_STATUS_OUTPUT_STRING:-<empty>})"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . db:status --format=json 2>/dev/null | tail -1"
V3_STATUS_JSON_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | tr -d ' \n\t')"

if grep -q '"migrations":{"applied":\["20260907000001"\]}' <<<"${V3_STATUS_JSON_STRING}" \
    && grep -q '"database":"melody_example_v3"' <<<"${V3_STATUS_JSON_STRING}" \
    && grep -q '"error":null' <<<"${V3_STATUS_JSON_STRING}"; then
    check_pass "v3 db:status --format=json renders one document naming the set, the database and no error"
else
    check_fail "the v3 db:status machine document is not the expected envelope (${V3_STATUS_JSON_STRING:-<empty>})"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . db:unlock >/dev/null 2>&1; echo status=\$?"
if grep -q 'status=0' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v3 db:unlock clears the lock table over a database nobody is migrating"
else
    check_fail "v3 db:unlock failed (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . db:rollback 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
if grep -qi 'rolled back' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v3 db:rollback reverted the last group (the live tables are dropped until the next boot)"
else
    check_fail "v3 db:rollback did not report the reverted group (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

V3_TABLE_COUNT_AFTER_ROLLBACK_STRING="$(e2e_mysql_scalar "melody_example_v3" "${V3_EXAMPLE_TABLE_COUNT_STATEMENT_STRING}")"
if [[ "0" = "${V3_TABLE_COUNT_AFTER_ROLLBACK_STRING}" ]]; then
    check_pass "the v3 example tables are gone from mysql after the rollback (read out of band; the audit table, which the set does not own, stands)"
else
    check_fail "the rollback left ${V3_TABLE_COUNT_AFTER_ROLLBACK_STRING:-<no answer>} v3 example tables standing"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . product:list 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
if grep -q 'prod-1' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "a fresh v3 resolution migrated and reseeded the emptied catalogue (prod-1 is back)"
else
    check_fail "the fresh v3 resolution did not restore the catalogue (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

V3_TABLE_COUNT_AFTER_RESTORE_STRING="$(e2e_mysql_scalar "melody_example_v3" "${V3_EXAMPLE_TABLE_COUNT_STATEMENT_STRING}")"
if [[ "8" = "${V3_TABLE_COUNT_AFTER_RESTORE_STRING}" ]]; then
    check_pass "the operator's set and the application's are one: all eight tables are back (read out of band)"
else
    check_fail "the restored schema holds ${V3_TABLE_COUNT_AFTER_RESTORE_STRING:-<no answer>} of the eight v3 example tables"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . debug:container service.example.user.repository >/dev/null 2>&1; echo status=\$?"
V3_USER_ROW_COUNT_STRING="$(e2e_mysql_scalar "melody_example_v3" "SELECT COUNT(*) FROM melody_example_v3_user")"
if grep -q 'status=0' <<<"${RUN_IN_DEV_OUTPUT_STRING}" && [[ "${V3_USER_ROW_COUNT_STRING}" =~ ^[1-9][0-9]*$ ]]; then
    check_pass "resolving the v3 user repository reseeded the user directory (rows read out of band)"
else
    check_fail "the v3 user repository resolution did not restore the directory (status ${RUN_IN_DEV_OUTPUT_STRING:-<empty>}, rows ${V3_USER_ROW_COUNT_STRING:-<no answer>})"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . db:status --format=json 2>/dev/null | tr -d ' \n\t' | grep -o '\"port\":[0-9]*' | head -1 | sed 's/^/default_/'
    go run . db:status --manager archive --format=json 2>/dev/null | tr -d ' \n\t' | grep -o '\"port\":[0-9]*' | head -1 | sed 's/^/archive_/'
    go run . db:status --manager nope --format=json >/tmp/migrate-status.json 2>/dev/null
    echo \"unknown_manager_exit=\$?\"
    echo \"unknown_manager_documents=\$(grep -c '^{' /tmp/migrate-status.json)\"
    tr -d ' \n\t' </tmp/migrate-status.json | grep -o '\"error\":{\"code\":\"[^\"]*\"' | head -1 | sed 's/^/unknown_manager_/'
    if tr -d ' \n\t' </tmp/migrate-status.json | grep -q '\"registered\":\[\"archive\",\"default\"\],\"requested\":\"nope\"'; then echo unknown_manager_named=1; else echo unknown_manager_named=0; fi
    go run . db:status 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g' | grep -c '| manager *| default (dedicated migration connection)' | sed 's/^/dedicated_label=/'
    rm -f /tmp/migrate-status.json"
V3_MIGRATE_MANAGER_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
if grep -qx 'default_"port":3306' <<<"${V3_MIGRATE_MANAGER_STRING}" && grep -qx 'archive_"port":5432' <<<"${V3_MIGRATE_MANAGER_STRING}"; then
    check_pass "db:status --manager archive reports the archive's postgres (5432) where the bare command reports the catalogue's mysql (3306)"
else
    check_fail "--manager did not choose the database the status reads ($(printf '%s' "${V3_MIGRATE_MANAGER_STRING}" | grep -o '^\(default\|archive\)_.*' | tr '\n' ' '))"
fi

if grep -qx 'unknown_manager_exit=1' <<<"${V3_MIGRATE_MANAGER_STRING}" && grep -qx 'unknown_manager_documents=1' <<<"${V3_MIGRATE_MANAGER_STRING}" \
    && grep -qx 'unknown_manager_"error":{"code":"migrate.failed"' <<<"${V3_MIGRATE_MANAGER_STRING}" && grep -qx 'unknown_manager_named=1' <<<"${V3_MIGRATE_MANAGER_STRING}"; then
    check_pass "db:status --manager nope --format=json exits 1 with one failure document naming the registered managers and the one requested"
else
    check_fail "the unknown manager was not refused in one json document ($(printf '%s' "${V3_MIGRATE_MANAGER_STRING}" | grep -o '^unknown_manager_.*' | tr '\n' ' '))"
fi

if grep -qx 'dedicated_label=1' <<<"${V3_MIGRATE_MANAGER_STRING}"; then
    check_pass "db:status names the manager it reports as the migration's dedicated connection"
else
    check_fail "db:status did not label the dedicated migration connection ($(printf '%s' "${V3_MIGRATE_MANAGER_STRING}" | grep -o '^dedicated_label=.*'))"
fi

check_section_end "V3 DATABASE MIGRATIONS" "${TAG_VALIDATE}" "e2e"

check_section_start "V3 MIGRATION LOCK HELD" "${TAG_VALIDATE}" "e2e"

V3_LOCK_PROBE_DATABASE_STRING="melody_example_v3_lockprobe"
e2e_mysql_scalar "mysql" "DROP DATABASE IF EXISTS \`${V3_LOCK_PROBE_DATABASE_STRING}\`; CREATE DATABASE \`${V3_LOCK_PROBE_DATABASE_STRING}\` CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci; CREATE TABLE \`${V3_LOCK_PROBE_DATABASE_STRING}\`.bun_migration_locks (id bigint NOT NULL AUTO_INCREMENT, table_name varchar(255) DEFAULT NULL, PRIMARY KEY (id), UNIQUE KEY table_name (table_name)); INSERT INTO \`${V3_LOCK_PROBE_DATABASE_STRING}\`.bun_migration_locks (table_name) VALUES ('bun_migrations')" >/dev/null
V3_LOCK_ROW_BEFORE_STRING="$(e2e_mysql_scalar "${V3_LOCK_PROBE_DATABASE_STRING}" "SELECT COUNT(*) FROM bun_migration_locks")"

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "WORK_DIRECTORY=/tmp/example-lock-held-e2e
    rm -rf \"\${WORK_DIRECTORY}\"
    mkdir -p \"\${WORK_DIRECTORY}\"
    if ! go build -o \"\${WORK_DIRECTORY}/example-lock\" . >/tmp/example-lock-build.log 2>&1; then
        echo build_failed=1
        exit 0
    fi
    cp .env \"\${WORK_DIRECTORY}/.env\"
    cd \"\${WORK_DIRECTORY}\" || exit 1
    printf 'MYSQL_DATABASE=${V3_LOCK_PROBE_DATABASE_STRING}\n' > .env.local
    STARTED_AT=\$(date +%s)
    timeout 90 ./example-lock app:info >/tmp/example-lock.log 2>&1
    echo \"lock_exit=\$?\"
    echo \"lock_waited_seconds=\$(( \$(date +%s) - STARTED_AT ))\"
    if grep -q '^melody: exiting with code 1 after unrecovered error: migration: the migration lock is held' /tmp/example-lock.log; then echo lock_refusal_certified=1; else echo lock_refusal_certified=0; fi
    if grep -q 'the migration lock is held.*\"unlockCommand\":\"db:unlock\"' var/log/dev.log 2>/dev/null; then echo lock_remedy_journaled=1; else echo lock_remedy_journaled=0; fi
    cd / && rm -rf \"\${WORK_DIRECTORY}\" /tmp/example-lock.log /tmp/example-lock-build.log"
V3_LOCK_HELD_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
V3_LOCK_ROW_AFTER_STRING="$(e2e_mysql_scalar "${V3_LOCK_PROBE_DATABASE_STRING}" "SELECT COUNT(*) FROM bun_migration_locks")"
e2e_mysql_scalar "mysql" "DROP DATABASE IF EXISTS \`${V3_LOCK_PROBE_DATABASE_STRING}\`" >/dev/null
printf '%s\n' "${V3_LOCK_HELD_OUTPUT_STRING}"

V3_LOCK_WAITED_STRING="$(printf '%s' "${V3_LOCK_HELD_OUTPUT_STRING}" | grep -o '^lock_waited_seconds=[0-9]*' | cut -d= -f2 || true)"
if [[ "1" == "${V3_LOCK_ROW_BEFORE_STRING}" ]] && grep -qx 'lock_exit=1' <<<"${V3_LOCK_HELD_OUTPUT_STRING}" \
    && [[ "${V3_LOCK_WAITED_STRING}" =~ ^[0-9]+$ ]] && [[ 25 -le ${V3_LOCK_WAITED_STRING} ]] \
    && grep -qx 'lock_refusal_certified=1' <<<"${V3_LOCK_HELD_OUTPUT_STRING}" && grep -qx 'lock_remedy_journaled=1' <<<"${V3_LOCK_HELD_OUTPUT_STRING}" \
    && [[ "1" == "${V3_LOCK_ROW_AFTER_STRING}" ]]; then
    check_pass "a lock row left in an unmigrated database is waited on for ${V3_LOCK_WAITED_STRING}s, then refused with exit 1 naming db:unlock, the row left in place (read out of band)"
else
    check_fail "the held migration lock was not waited on and refused with its remedy (row before ${V3_LOCK_ROW_BEFORE_STRING:-?}, after ${V3_LOCK_ROW_AFTER_STRING:-?}; $(printf '%s' "${V3_LOCK_HELD_OUTPUT_STRING}" | grep -o '^lock_[a-z_]*=.*' | tr '\n' ' '))"
fi

check_section_end "V3 MIGRATION LOCK HELD" "${TAG_VALIDATE}" "e2e"

check_section_start "V3 ROLE GRANT" "${TAG_VALIDATE}" "e2e"

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "wget -q -S -O /dev/null --header='Content-Type: application/json' --post-data='{\"username\":\"user\",\"password\":\"user\"}' --header='Accept: application/json' \"\${EXAMPLE_BASE_URL}/login/\" 2>&1 | sed -n 's/^ *Set-Cookie: *\([^;]*\).*/session_cookie=\1/p' | head -1"
V3_AUTHORITY_COOKIE_STRING="$(sed -n 's/^session_cookie=//p' <<<"${RUN_IN_DEV_OUTPUT_STRING}" | head -1 || true)"
V3_AUTHORITY_STATUS_SNIPPET_STRING="wget -q -S -O /dev/null --header='Cookie: ${V3_AUTHORITY_COOKIE_STRING}' --header='Accept: application/json' \"\${EXAMPLE_BASE_URL}/outbox/status\" 2>&1 | sed -n 's/^ *HTTP\/[0-9.]* \([0-9]*\).*/status=\1/p' | tail -1"
run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "${V3_AUTHORITY_STATUS_SNIPPET_STRING}"
V3_STATUS_BEFORE_GRANT_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | sed -n 's/^status=//p' | tail -1)"

V3_ADMIN_ROLES_STRING="$(e2e_mysql_scalar "melody_example_v3" "SELECT roles FROM melody_example_v3_user WHERE id = 'user-3'")"
run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "COOKIE=\$(wget -q -S -O /dev/null --header='Content-Type: application/json' --post-data='{\"username\":\"admin\",\"password\":\"admin\"}' --header='Accept: application/json' \"\${EXAMPLE_BASE_URL}/login/\" 2>&1 | sed -n 's/^ *Set-Cookie: *\([^;]*\).*/\1/p' | head -1)
    for ROUTE in /categories/api/read/ /products/api/read/; do
        wget -q -S -O /dev/null --header \"Cookie: \${COOKIE}\" --header='Accept: application/json' \"\${EXAMPLE_BASE_URL}\${ROUTE}\" 2>&1 | sed -n 's/^ *HTTP\/[0-9.]* \([0-9]*\).*/status=\1/p' | tail -1
    done"
V3_ADMIN_STATUSES_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | sed -n 's/^status=//p' | tr '\n' ',')"
if [[ "ROLE_ADMIN" = "${V3_ADMIN_ROLES_STRING}" && "200,200" = "${V3_ADMIN_STATUSES_STRING%,}" ]]; then
    check_pass "the admin is stored with ROLE_ADMIN alone and reads the catalogue and the products through the role hierarchy"
else
    check_fail "the flat seed or the hierarchy did not hold: admin roles ${V3_ADMIN_ROLES_STRING:-<no answer>}, catalogue and products answered ${V3_ADMIN_STATUSES_STRING:-<none>}"
fi

V3_GRANT_AUDIT_BEFORE_STRING="$(e2e_mysql_scalar "melody_example_v3" "SELECT COALESCE(MAX(id), 0) FROM melody_example_v3_audit")"
run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . example:grant:role --role ROLE_EDITOR user 2>&1 | sed 's/\x1b\[[0-9;]*m//g'"
V3_GRANTED_ROLES_STRING="$(e2e_mysql_scalar "melody_example_v3" "SELECT roles FROM melody_example_v3_user WHERE id = 'user-1'")"
if grep -q 'granted role "ROLE_EDITOR" to user "user"' <<<"${RUN_IN_DEV_OUTPUT_STRING}" \
    && [[ "ROLE_USER,ROLE_EDITOR" = "${V3_GRANTED_ROLES_STRING}" ]]; then
    check_pass "v3 example:grant:role wrote the widened role set through the atomic door (row read out of band)"
else
    check_fail "the v3 grant did not land on the row: output ${RUN_IN_DEV_OUTPUT_STRING:-<empty>}, roles ${V3_GRANTED_ROLES_STRING:-<no answer>}"
fi

V3_GRANT_ACTOR_STRING="$(e2e_mysql_scalar "melody_example_v3" "SELECT actor FROM melody_example_v3_audit WHERE id > ${V3_GRANT_AUDIT_BEFORE_STRING:-0} AND entity = 'user' AND entity_id = 'user-1' ORDER BY id DESC LIMIT 1")"
V3_GRANT_PROCESS_ID_STRING="${V3_GRANT_ACTOR_STRING#process:}"
run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "grep -c '\"message\":\"starting cli application\".*\"processId\":\"${V3_GRANT_PROCESS_ID_STRING:-none}\"' var/log/dev.log"
if [[ "${V3_GRANT_ACTOR_STRING}" =~ ^process:[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$ ]] && [[ "1" = "${RUN_IN_DEV_OUTPUT_STRING}" ]]; then
    check_pass "the grant's audit row names the console run as its actor (${V3_GRANT_ACTOR_STRING}), the process id of the run's own journal record"
else
    check_fail "the grant's audit actor is ${V3_GRANT_ACTOR_STRING:-<no row>}, with ${RUN_IN_DEV_OUTPUT_STRING:-<no answer>} journal records starting that process: wanted process:<the run's id> and exactly one"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . example:grant:role -r ROLE_EDITOR user 2>&1 | sed 's/\x1b\[[0-9;]*m//g'"
V3_REGRANTED_ROLES_STRING="$(e2e_mysql_scalar "melody_example_v3" "SELECT roles FROM melody_example_v3_user WHERE id = 'user-1'")"
if grep -q 'already holds role "ROLE_EDITOR"' <<<"${RUN_IN_DEV_OUTPUT_STRING}" \
    && [[ "ROLE_USER,ROLE_EDITOR" = "${V3_REGRANTED_ROLES_STRING}" ]]; then
    check_pass "a second grant of the same role is answered as held and appends nothing"
else
    check_fail "the second grant did not read the row as held: output ${RUN_IN_DEV_OUTPUT_STRING:-<empty>}, roles ${V3_REGRANTED_ROLES_STRING:-<no answer>}"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . example:grant:role user >/tmp/grant-bare.log 2>&1; echo \"bare_exit=\$?\"; if grep -q 'Required flag \"role\" not set' /tmp/grant-bare.log; then echo bare_named=1; else echo bare_named=0; fi; rm -f /tmp/grant-bare.log"
V3_BARE_GRANT_ROLES_STRING="$(e2e_mysql_scalar "melody_example_v3" "SELECT roles FROM melody_example_v3_user WHERE id = 'user-1'")"
if grep -qx 'bare_exit=1' <<<"${RUN_IN_DEV_OUTPUT_STRING}" && grep -qx 'bare_named=1' <<<"${RUN_IN_DEV_OUTPUT_STRING}" \
    && [[ "ROLE_USER,ROLE_EDITOR" = "${V3_BARE_GRANT_ROLES_STRING}" ]]; then
    check_pass "example:grant:role without --role is refused before it runs, naming the required flag, and the row is untouched"
else
    check_fail "the grant without --role was not refused by the framework: ${RUN_IN_DEV_OUTPUT_STRING:-<empty>}, roles ${V3_BARE_GRANT_ROLES_STRING:-<no answer>}"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "${V3_AUTHORITY_STATUS_SNIPPET_STRING}"
V3_STATUS_AFTER_GRANT_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | sed -n 's/^status=//p' | tail -1)"
if [[ -n "${V3_AUTHORITY_COOKIE_STRING}" && "403" = "${V3_STATUS_BEFORE_GRANT_STRING}" && "200" = "${V3_STATUS_AFTER_GRANT_STRING}" ]]; then
    check_pass "a session opened before the grant carries the granted role on its next request (403 before, 200 after)"
else
    check_fail "the session did not follow the account's roles: cookie ${V3_AUTHORITY_COOKIE_STRING:-<none>}, before ${V3_STATUS_BEFORE_GRANT_STRING:-<none>}, after ${V3_STATUS_AFTER_GRANT_STRING:-<none>}"
fi

e2e_mysql_scalar "melody_example_v3" "UPDATE melody_example_v3_user SET password = CONCAT(password, 'x') WHERE id = 'user-1'" >/dev/null
run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "${V3_AUTHORITY_STATUS_SNIPPET_STRING}"
V3_STATUS_AFTER_PASSWORD_STRING="$(printf '%s' "${RUN_IN_DEV_OUTPUT_STRING}" | sed -n 's/^status=//p' | tail -1)"
if [[ "401" = "${V3_STATUS_AFTER_PASSWORD_STRING}" ]]; then
    check_pass "a password changed behind the application closes the session opened under the old one (answered ${V3_STATUS_AFTER_PASSWORD_STRING})"
else
    check_fail "the session outlived the password change: answered ${V3_STATUS_AFTER_PASSWORD_STRING:-<none>}"
fi

check_section_end "V3 ROLE GRANT" "${TAG_VALIDATE}" "e2e"

check_section_start "V3 DATABASE RESET" "${TAG_VALIDATE}" "e2e"

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . example:db:reset 2>&1 | sed 's/\x1b\[[0-9;]*m//g'"
V3_RESET_REFUSAL_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
V3_TABLE_COUNT_AFTER_REFUSAL_STRING="$(e2e_mysql_scalar "melody_example_v3" "${V3_EXAMPLE_TABLE_COUNT_STATEMENT_STRING}")"

if grep -q 'nothing was touched' <<<"${V3_RESET_REFUSAL_STRING}" \
    && grep -q 'melody_example_v3_two_factor' <<<"${V3_RESET_REFUSAL_STRING}" \
    && [[ "8" = "${V3_TABLE_COUNT_AFTER_REFUSAL_STRING}" ]]; then
    check_pass "v3 example:db:reset without --force names what it would drop and drops nothing (8 tables still standing)"
else
    check_fail "the v3 reset refusal did not hold (${V3_RESET_REFUSAL_STRING:-<empty>}, tables ${V3_TABLE_COUNT_AFTER_REFUSAL_STRING:-<no answer>})"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . example:db:reset --force 2>&1 | sed 's/\x1b\[[0-9;]*m//g'"
if grep -q 'catalogue reset: the schema was dropped and recreated on mysql:3306/melody_example_v3' <<<"${RUN_IN_DEV_OUTPUT_STRING}" \
    && grep -q 'the nomenclature was reseeded' <<<"${RUN_IN_DEV_OUTPUT_STRING}" \
    && grep -q 'cache cleared: the shared cache' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v3 example:db:reset --force reports each step it performed, where, and the cache it cleared"
else
    check_fail "v3 example:db:reset --force did not report its steps (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

V3_BOOKKEEPING_COUNT_STRING="$(e2e_mysql_scalar "melody_example_v3" "SELECT COUNT(*) FROM bun_migrations")"
V3_TABLE_COUNT_AFTER_RESET_STRING="$(e2e_mysql_scalar "melody_example_v3" "${V3_EXAMPLE_TABLE_COUNT_STATEMENT_STRING}")"
if [[ "1" = "${V3_BOOKKEEPING_COUNT_STRING}" ]] && [[ "8" = "${V3_TABLE_COUNT_AFTER_RESET_STRING}" ]]; then
    check_pass "the v3 reset left one bookkeeping row and all eight tables (read out of band)"
else
    check_fail "the v3 reset left ${V3_BOOKKEEPING_COUNT_STRING:-<no answer>} bookkeeping row(s) and ${V3_TABLE_COUNT_AFTER_RESET_STRING:-<no answer>} table(s)"
fi

V3_AUDIT_ROW_COUNT_STRING="$(e2e_mysql_scalar "melody_example_v3" "SELECT COUNT(*) FROM melody_example_v3_audit")"
V3_AUDIT_GROUPED_COUNT_STRING="$(e2e_mysql_scalar "melody_example_v3" "SELECT COUNT(*) FROM melody_example_v3_audit a JOIN melody_audit_transaction t ON t.id = a.transaction_id WHERE a.operation = 'INSERT' AND t.extras LIKE '%example:db:reset%'")"
V3_AUDIT_TRANSACTION_STRING="$(e2e_mysql_scalar "melody_example_v3" "SELECT CONCAT(COUNT(*), '|', MIN(actor)) FROM melody_audit_transaction")"
V3_AUDIT_TABLE_COUNT_STRING="$(e2e_mysql_scalar "melody_example_v3" "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = 'melody_example_v3' AND table_name = 'melody_example_v3_audit'")"
if [[ "8" = "${V3_AUDIT_ROW_COUNT_STRING}" ]] && [[ "8" = "${V3_AUDIT_GROUPED_COUNT_STRING}" ]] && [[ "1" = "${V3_AUDIT_TABLE_COUNT_STRING}" ]] \
    && [[ "${V3_AUDIT_TRANSACTION_STRING}" =~ ^1\|process:[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$ ]]; then
    check_pass "the v3 reset emptied the trail and wrote the reseed into it as one transaction: 8 insert entries under the run's ${V3_AUDIT_TRANSACTION_STRING#1|} (read out of band)"
else
    check_fail "the v3 trail after the reset holds ${V3_AUDIT_ROW_COUNT_STRING:-<no answer>} row(s), ${V3_AUDIT_GROUPED_COUNT_STRING:-<no answer>} grouped under the reset, transaction rows ${V3_AUDIT_TRANSACTION_STRING:-<no answer>}, table ${V3_AUDIT_TABLE_COUNT_STRING:-<no answer>}"
fi

V3_SEEDED_COUNT_STRING="$(e2e_mysql_scalar "melody_example_v3" "SELECT CONCAT_WS('/', (SELECT COUNT(*) FROM melody_example_v3_category), (SELECT COUNT(*) FROM melody_example_v3_currency), (SELECT COUNT(*) FROM melody_example_v3_product), (SELECT COUNT(*) FROM melody_example_v3_user))")"
if [[ "${V3_SEEDED_COUNT_STRING}" =~ ^[1-9][0-9]*/[1-9][0-9]*/[1-9][0-9]*/[1-9][0-9]*$ ]]; then
    check_pass "the v3 reset reseeded all four nomenclatures in one pass (categories/currencies/products/accounts = ${V3_SEEDED_COUNT_STRING})"
else
    check_fail "the v3 reset left categories/currencies/products/accounts = ${V3_SEEDED_COUNT_STRING:-<no answer>}, one of them empty"
fi

check_section_end "V3 DATABASE RESET" "${TAG_VALIDATE}" "e2e"

check_section_start "V3 SCHEMA DRIFT" "${TAG_VALIDATE}" "e2e"

e2e_mysql_scalar "melody_example_v3" "ALTER TABLE melody_example_v3_currency DROP COLUMN provider_rate_as_of" >/dev/null

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "set -o pipefail; go run . product:list 2>&1 | sed 's/\x1b\[[0-9;]*m//g'"
if [[ 0 -ne ${RUN_IN_DEV_STATUS_INTEGER} ]] \
    && grep -q 'melody_example_v3_currency lacks provider_rate_as_of' <<<"${RUN_IN_DEV_OUTPUT_STRING}" \
    && grep -q 'run example:db:reset --force' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v3 product:list over a volume lacking a column refuses it by table and column and names the reset"
else
    check_fail "v3 product:list over a volume lacking provider_rate_as_of answered status ${RUN_IN_DEV_STATUS_INTEGER}: ${RUN_IN_DEV_OUTPUT_STRING:-<empty>}"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . example:db:reset --force >/dev/null 2>&1"
run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "set -o pipefail; go run . product:list 2>&1 | sed 's/\x1b\[[0-9;]*m//g'"
if [[ 0 -eq ${RUN_IN_DEV_STATUS_INTEGER} ]]; then
    check_pass "v3 product:list runs again once example:db:reset --force brought the volume to the present schema"
else
    check_fail "v3 product:list after the reset answered status ${RUN_IN_DEV_STATUS_INTEGER}: ${RUN_IN_DEV_OUTPUT_STRING:-<empty>}"
fi

e2e_mysql_scalar "melody_example_v3" "UPDATE melody_example_v3_schema_fingerprint SET fingerprint = REPEAT('0', 64) WHERE set_name = 'catalogue'" >/dev/null

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "set -o pipefail; go run . product:list 2>&1 | sed 's/\x1b\[[0-9;]*m//g'"
if [[ 0 -ne ${RUN_IN_DEV_STATUS_INTEGER} ]] \
    && grep -q 'built from another schema than this code' <<<"${RUN_IN_DEV_OUTPUT_STRING}" \
    && grep -q 'run example:db:reset --force' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v3 product:list over a volume built from another schema refuses it by its fingerprint and names the reset"
else
    check_fail "v3 product:list over a volume with another fingerprint answered status ${RUN_IN_DEV_STATUS_INTEGER}: ${RUN_IN_DEV_OUTPUT_STRING:-<empty>}"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . example:db:reset --force >/dev/null 2>&1"
run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "set -o pipefail; go run . product:list 2>&1 | sed 's/\x1b\[[0-9;]*m//g'"
if [[ 0 -eq ${RUN_IN_DEV_STATUS_INTEGER} ]]; then
    check_pass "v3 product:list runs again once example:db:reset --force rebuilt the volume under this code's fingerprint"
else
    check_fail "v3 product:list after the fingerprint reset answered status ${RUN_IN_DEV_STATUS_INTEGER}: ${RUN_IN_DEV_OUTPUT_STRING:-<empty>}"
fi

check_section_end "V3 SCHEMA DRIFT" "${TAG_VALIDATE}" "e2e"

check_section_start "V3 CACHE CLEAR" "${TAG_VALIDATE}" "e2e"

V3_CACHE_PRODUCT_LIST_COUNT_COMMAND_STRING='P="melody-example-v3:cache:*example-product-list"; printf "*2\r\n\$4\r\nKEYS\r\n\$${#P}\r\n${P}\r\n" | nc -w 2 redis 6379 | head -1 | tr -d "\r*"'

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . product:list >/dev/null 2>&1; ${V3_CACHE_PRODUCT_LIST_COUNT_COMMAND_STRING}"
V3_CACHE_COUNT_BEFORE_STRING="${RUN_IN_DEV_OUTPUT_STRING}"

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "set -o pipefail; go run . example:cache:clear 2>&1 | sed 's/\x1b\[[0-9;]*m//g'"
if [[ 0 -eq ${RUN_IN_DEV_STATUS_INTEGER} ]] && grep -q 'cache cleared: the shared cache' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v3 example:cache:clear exits zero and says it cleared the shared cache"
else
    check_fail "v3 example:cache:clear did not report a cleared shared cache (status ${RUN_IN_DEV_STATUS_INTEGER}: ${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "${V3_CACHE_PRODUCT_LIST_COUNT_COMMAND_STRING}"
V3_CACHE_COUNT_AFTER_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
if [[ "${V3_CACHE_COUNT_BEFORE_STRING}" =~ ^[0-9]+$ ]] && [[ "${V3_CACHE_COUNT_AFTER_STRING}" =~ ^[0-9]+$ ]] \
    && [[ 0 -lt ${V3_CACHE_COUNT_BEFORE_STRING} ]] && [[ ${V3_CACHE_COUNT_AFTER_STRING} -lt ${V3_CACHE_COUNT_BEFORE_STRING} ]]; then
    check_pass "v3 example:cache:clear removed the product list a listing had cached (read out of redis: ${V3_CACHE_COUNT_BEFORE_STRING} -> ${V3_CACHE_COUNT_AFTER_STRING})"
else
    check_fail "v3 example:cache:clear left the cached product list standing (read out of redis: ${V3_CACHE_COUNT_BEFORE_STRING:-<no answer>} -> ${V3_CACHE_COUNT_AFTER_STRING:-<no answer>})"
fi

V3_CACHE_LIST_DIGEST_STATEMENT_STRING="SELECT COALESCE(SUM(COUNT_STAR),0) FROM performance_schema.events_statements_summary_by_digest WHERE SCHEMA_NAME='melody_example_v3' AND DIGEST_TEXT LIKE 'SELECT%FROM \`melody_example_v3_product\` AS \`product\` ORDER BY%'"
V3_CACHE_PRODUCT_LIST_KEYS_COMMAND_STRING='P="melody-example-v3:cache:*example-product-list"; printf "*2\r\n\$4\r\nKEYS\r\n\$${#P}\r\n${P}\r\n" | nc -w 2 redis 6379 | tr -d "\r" | grep -v "^[*$]" | sort'

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . example:cache:clear >/dev/null 2>&1; ${V3_CACHE_PRODUCT_LIST_KEYS_COMMAND_STRING}"
V3_CACHE_KEYS_AFTER_CLEAR_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
V3_CACHE_DIGEST_BEFORE_STRING="$(e2e_mysql_scalar "melody_example_v3" "${V3_CACHE_LIST_DIGEST_STATEMENT_STRING}")"

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "${EXAMPLE_SIGN_IN_SNIPPET}
    for _ in 1 2 3 4 5 6 7 8; do
        wget -q -O /dev/null --header=\"\${SESSION_COOKIE_HEADER}\" --header='Accept: application/json' \"\${EXAMPLE_BASE_URL}/products/api/read/\" 2>/dev/null &
    done
    wait
${EXAMPLE_SIGN_OUT_SNIPPET}
    ${V3_CACHE_PRODUCT_LIST_KEYS_COMMAND_STRING}"
V3_CACHE_KEYS_AFTER_RACE_STRING="$(printf '%s\n' "${RUN_IN_DEV_OUTPUT_STRING}" | grep 'example-product-list' || true)"
V3_CACHE_DIGEST_AFTER_STRING="$(e2e_mysql_scalar "melody_example_v3" "${V3_CACHE_LIST_DIGEST_STATEMENT_STRING}")"
V3_CACHE_FRESH_KEY_STRING="$(comm -13 <(printf '%s\n' "${V3_CACHE_KEYS_AFTER_CLEAR_STRING}" | grep 'example-product-list' | sort) <(printf '%s\n' "${V3_CACHE_KEYS_AFTER_RACE_STRING}" | sort) || true)"
V3_CACHE_FRESH_KEY_COUNT_INTEGER="$(printf '%s' "${V3_CACHE_FRESH_KEY_STRING}" | grep -c 'example-product-list' || true)"

if [[ "${V3_CACHE_DIGEST_BEFORE_STRING}" =~ ^[0-9]+$ ]] && [[ "${V3_CACHE_DIGEST_AFTER_STRING}" =~ ^[0-9]+$ ]] \
    && [[ 1 -eq $((V3_CACHE_DIGEST_AFTER_STRING - V3_CACHE_DIGEST_BEFORE_STRING)) ]] && [[ 1 -eq ${V3_CACHE_FRESH_KEY_COUNT_INTEGER} ]]; then
    check_pass "eight concurrent listings on an empty cache ran the listing's select once and left one key (read out of performance_schema and redis)"
else
    check_fail "the concurrent listings were not coalesced (select executions ${V3_CACHE_DIGEST_BEFORE_STRING:-?} -> ${V3_CACHE_DIGEST_AFTER_STRING:-?}, fresh keys ${V3_CACHE_FRESH_KEY_COUNT_INTEGER:-?})"
fi

V3_CACHE_CORRUPT_PAYLOAD_STRING='not-a-gob-payload'
run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "K='$(head -1 <<<"${V3_CACHE_FRESH_KEY_STRING}")'
    V='${V3_CACHE_CORRUPT_PAYLOAD_STRING}'
    printf \"*3\r\n\\\$3\r\nSET\r\n\\\$\${#K}\r\n\${K}\r\n\\\$\${#V}\r\n\${V}\r\n\" | nc -w 2 redis 6379 | tr -d '\r' | sed 's/^/planted=/'
    printf \"*2\r\n\\\$6\r\nSTRLEN\r\n\\\$\${#K}\r\n\${K}\r\n\" | nc -w 2 redis 6379 | tr -d '\r:' | sed 's/^/length_planted=/'
${EXAMPLE_SIGN_IN_SNIPPET}
    wget -q -O- --header=\"\${SESSION_COOKIE_HEADER}\" --header='Accept: application/json' \"\${EXAMPLE_BASE_URL}/products/api/read/\" 2>/dev/null | grep -o '\"success\":true' | head -1 | sed 's/^/listing=/'
${EXAMPLE_SIGN_OUT_SNIPPET}
    printf \"*2\r\n\\\$6\r\nSTRLEN\r\n\\\$\${#K}\r\n\${K}\r\n\" | nc -w 2 redis 6379 | tr -d '\r:' | sed 's/^/length_healed=/'"
V3_CACHE_HEAL_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
V3_CACHE_LENGTH_PLANTED_STRING="$(printf '%s' "${V3_CACHE_HEAL_OUTPUT_STRING}" | grep -o '^length_planted=[0-9]*' | cut -d= -f2 || true)"
V3_CACHE_LENGTH_HEALED_STRING="$(printf '%s' "${V3_CACHE_HEAL_OUTPUT_STRING}" | grep -o '^length_healed=[0-9]*' | cut -d= -f2 || true)"
if grep -q '^planted=+OK' <<<"${V3_CACHE_HEAL_OUTPUT_STRING}" && [[ "${#V3_CACHE_CORRUPT_PAYLOAD_STRING}" == "${V3_CACHE_LENGTH_PLANTED_STRING}" ]] \
    && grep -q '^listing="success":true' <<<"${V3_CACHE_HEAL_OUTPUT_STRING}" \
    && [[ "${V3_CACHE_LENGTH_HEALED_STRING}" =~ ^[0-9]+$ ]] && [[ 0 -lt ${V3_CACHE_LENGTH_HEALED_STRING} ]] && [[ "${V3_CACHE_LENGTH_PLANTED_STRING}" != "${V3_CACHE_LENGTH_HEALED_STRING}" ]]; then
    check_pass "a corrupt payload planted under the product list is answered as a miss and replaced (${V3_CACHE_LENGTH_PLANTED_STRING} -> ${V3_CACHE_LENGTH_HEALED_STRING} bytes, listing 200)"
else
    check_fail "the corrupt payload did not heal (${V3_CACHE_HEAL_OUTPUT_STRING:-<empty>})"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "${EXAMPLE_SIGN_IN_SNIPPET}
    for READ in 1 2 3; do
        wget -q -O- --header=\"\${SESSION_COOKIE_HEADER}\" --header='Accept: application/json' \"\${EXAMPLE_BASE_URL}/products/api/read/prod-1/\" 2>/dev/null | grep -o '\"views\":[0-9]*' | head -1 | sed \"s/^\\\"views\\\":/views_\${READ}=/\"
    done
    wget -q -O /dev/null --header=\"\${SESSION_COOKIE_HEADER}\" --header='Accept: application/json' \"\${EXAMPLE_BASE_URL}/products/api/read/zz-e2e-absent-product/\" 2>/dev/null
${EXAMPLE_SIGN_OUT_SNIPPET}
    P='melody-example-v3:cache:*example-product-views-prod-1'
    K=\$(printf \"*2\r\n\\\$4\r\nKEYS\r\n\\\$\${#P}\r\n\${P}\r\n\" | nc -w 2 redis 6379 | tr -d '\r' | grep -v '^[*\$]' | head -1)
    printf \"*2\r\n\\\$3\r\nGET\r\n\\\$\${#K}\r\n\${K}\r\n\" | nc -w 2 redis 6379 | tr -d '\r' | grep -v '^\\\$' | head -1 | sed 's/^/stored=/'
    A='melody-example-v3:cache:*example-product-views-zz-e2e-absent-product'
    printf \"*2\r\n\\\$4\r\nKEYS\r\n\\\$\${#A}\r\n\${A}\r\n\" | nc -w 2 redis 6379 | head -1 | tr -d '\r*' | sed 's/^/absent_keys=/'"
V3_PRODUCT_VIEWS_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
v3_product_views_value() {
    printf '%s' "${V3_PRODUCT_VIEWS_STRING}" | grep -o "^${1}=[0-9]*" | head -1 | cut -d= -f2 || true
}
V3_PRODUCT_VIEWS_FIRST_STRING="$(v3_product_views_value views_1)"
V3_PRODUCT_VIEWS_THIRD_STRING="$(v3_product_views_value views_3)"
if [[ "${V3_PRODUCT_VIEWS_FIRST_STRING}" =~ ^[0-9]+$ ]] && [[ "${V3_PRODUCT_VIEWS_THIRD_STRING}" =~ ^[0-9]+$ ]] \
    && [[ 2 -eq $((V3_PRODUCT_VIEWS_THIRD_STRING - V3_PRODUCT_VIEWS_FIRST_STRING)) ]] \
    && [[ "${V3_PRODUCT_VIEWS_THIRD_STRING}" == "$(v3_product_views_value stored)" ]] \
    && [[ "0" == "$(v3_product_views_value absent_keys)" ]]; then
    check_pass "three reads of prod-1 count ${V3_PRODUCT_VIEWS_FIRST_STRING} -> ${V3_PRODUCT_VIEWS_THIRD_STRING}, the counter read out of redis holds the last, and an absent product leaves none"
else
    check_fail "the product view counter did not hold ($(printf '%s' "${V3_PRODUCT_VIEWS_STRING}" | grep -o '^\(views_[0-9]\|stored\|absent_keys\)=[0-9]*' | tr '\n' ' '))"
fi

check_section_end "V3 CACHE CLEAR" "${TAG_VALIDATE}" "e2e"

check_section_start "V3 PLATFORM CHECK" "${TAG_VALIDATE}" "e2e"

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "${EXAMPLE_SIGN_IN_SNIPPET}
    platform_status() {
        wget -q -S -O /dev/null --header=\"\${SESSION_COOKIE_HEADER}\" --header='Accept: application/json' \"\${EXAMPLE_BASE_URL}/platform/check\" 2>&1 | sed -n 's/^ *HTTP\/[0-9.]* \([0-9]*\).*/\1/p' | head -1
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
    echo \"lease_planted=\$(redis_command SET example.platform.check held-by-the-e2e-harness NX PX 15000)\"
    echo \"platform_held=\$(platform_status)\"
    echo \"lease_removed=\$(redis_command DEL example.platform.check)\"
    echo \"platform_after=\$(platform_status)\"
${EXAMPLE_SIGN_OUT_SNIPPET}
    BUCKET=\$(grep '^S3_BUCKET=' .env | cut -d= -f2)
    echo \"probe_object=\$(wget -q -S -O /dev/null \"http://localstack:4566/\${BUCKET}/example/platform-check.txt\" 2>&1 | sed -n 's/^ *HTTP\/[0-9.]* \([0-9]*\).*/\1/p' | head -1)\"
    echo \"control_put=\$(raw_status localstack:4566 'PUT /%s/example/e2e-platform-control.txt HTTP/1.1\r\nHost: localstack:4566\r\nContent-Length: 7\r\nConnection: close\r\n\r\ncontrol' \"\${BUCKET}\")\"
    echo \"control_object=\$(wget -q -S -O /dev/null \"http://localstack:4566/\${BUCKET}/example/e2e-platform-control.txt\" 2>&1 | sed -n 's/^ *HTTP\/[0-9.]* \([0-9]*\).*/\1/p' | head -1)\"
    echo \"control_delete=\$(raw_status localstack:4566 'DELETE /%s/example/e2e-platform-control.txt HTTP/1.1\r\nHost: localstack:4566\r\nConnection: close\r\n\r\n' \"\${BUCKET}\")\"
    echo \"control_removed=\$(wget -q -S -O /dev/null \"http://localstack:4566/\${BUCKET}/example/e2e-platform-control.txt\" 2>&1 | sed -n 's/^ *HTTP\/[0-9.]* \([0-9]*\).*/\1/p' | head -1)\""
V3_PLATFORM_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
printf '%s\n' "${V3_PLATFORM_OUTPUT_STRING}"

platform_output_has() {
    grep -qx "${1}" <<<"${V3_PLATFORM_OUTPUT_STRING}"
}

if platform_output_has 'platform_before=200' && platform_output_has 'lease_planted=+OK' && platform_output_has 'platform_held=409' \
    && platform_output_has 'lease_removed=:1' && platform_output_has 'platform_after=200'; then
    check_pass "the platform check answers 409 while its lease is held out of band, and 200 on either side of it"
else
    check_fail "the platform check did not honour the held lease ($(printf '%s' "${V3_PLATFORM_OUTPUT_STRING}" | grep -o '^\(platform\|lease\)_[a-z_]*=.*' | tr '\n' ' '))"
fi

if platform_output_has 'control_put=200' && platform_output_has 'control_delete=204'; then
    check_pass "the harness's control object was written and deleted, localstack answering 200 and 204"
else
    check_fail "the control object's writes were not answered as expected ($(printf '%s' "${V3_PLATFORM_OUTPUT_STRING}" | grep -o '^control_\(put\|delete\)=.*' | tr '\n' ' '), wanted control_put=200 control_delete=204)"
fi

if platform_output_has 'probe_object=404' && platform_output_has 'control_object=200' && platform_output_has 'control_removed=404'; then
    check_pass "the platform check left no probe object in the bucket, where an object the harness put there reads back (read out of band)"
else
    check_fail "the bucket read did not show the probe object gone beside a visible control ($(printf '%s' "${V3_PLATFORM_OUTPUT_STRING}" | grep -o '^\(probe\|control\)_\(object\|removed\)=.*' | tr '\n' ' '))"
fi

check_section_end "V3 PLATFORM CHECK" "${TAG_VALIDATE}" "e2e"

check_section_start "V3 MAILER SEND" "${TAG_VALIDATE}" "e2e"

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "${RAW_STATUS_SNIPPET}
    NONCE=\$(date +%s%N)
    go run . mailer:send --to ada@example.com --subject e2e-mailer-\${NONCE} --text hello-\${NONCE} >/tmp/mailer-send.log 2>&1
    echo \"send_exit=\$?\"
    SEARCH=''
    for _ in \$(seq 1 150); do
        SEARCH=\$(wget -q -O - \"\${MAILPIT_API_URL}/api/v1/search?query=subject:e2e-mailer-\${NONCE}\" 2>/dev/null)
        if printf '%s' \"\${SEARCH}\" | grep -q '\"messages_count\":1'; then
            break
        fi
        sleep 0.2
    done
    printf '%s' \"\${SEARCH}\" | grep -o '\"messages_count\":[0-9]*' | sed 's/^\"messages_count\":/received=/'
    ID=\$(printf '%s' \"\${SEARCH}\" | grep -o '\"ID\":\"[^\"]*\"' | head -1 | cut -d'\"' -f4)
    MESSAGE=\$(wget -q -O - \"\${MAILPIT_API_URL}/api/v1/message/\${ID}\" 2>/dev/null)
    if printf '%s' \"\${MESSAGE}\" | grep -q \"\\\"Text\\\":\\\"hello-\${NONCE}\"; then echo text_body=1; else echo text_body=0; fi
    if printf '%s' \"\${MESSAGE}\" | sed -n 's/.*\"HTML\":\"\(.*\)\",\"Size\".*/\1/p' | grep -q \"hello-\${NONCE}\"; then echo html_body=1; else echo html_body=0; fi
    RAW=\$(wget -q -O - \"\${MAILPIT_API_URL}/api/v1/message/\${ID}/raw\" 2>/dev/null)
    printf '%s\n' \"\${RAW}\" | grep -i '^Content-Type:' | sed 's/;.*//' | tr -d '\r' | tr '\n' ',' | sed 's/^/structure=/'
    echo
    BODY=\"{\\\"IDs\\\":[\\\"\${ID}\\\"]}\"
    echo \"mail_removed=\$(raw_status mailpit:8025 'DELETE /api/v1/messages HTTP/1.1\r\nHost: mailpit\r\nContent-Type: application/json\r\nContent-Length: %s\r\nConnection: close\r\n\r\n%s' \"\${#BODY}\" \"\${BODY}\")\"
    rm -f /tmp/mailer-send.log"
V3_MAILER_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
printf '%s\n' "${V3_MAILER_OUTPUT_STRING}"

if grep -qx 'send_exit=0' <<<"${V3_MAILER_OUTPUT_STRING}" && grep -qx 'received=1' <<<"${V3_MAILER_OUTPUT_STRING}" \
    && grep -qx 'text_body=1' <<<"${V3_MAILER_OUTPUT_STRING}" && grep -qx 'html_body=1' <<<"${V3_MAILER_OUTPUT_STRING}"; then
    check_pass "mailer:send delivered one message to the relay, carrying the text in both its plain and html bodies (read out of mailpit)"
else
    check_fail "mailer:send did not deliver the message it was given ($(printf '%s' "${V3_MAILER_OUTPUT_STRING}" | grep -o '^\(send_exit\|received\|text_body\|html_body\)=.*' | tr '\n' ' '))"
fi

if grep -qx 'mail_removed=200' <<<"${V3_MAILER_OUTPUT_STRING}"; then
    check_pass "the delivered message was removed from mailpit, which answered 200"
else
    check_fail "mailpit did not answer the removal of the delivered message ($(printf '%s' "${V3_MAILER_OUTPUT_STRING}" | grep -o '^mail_removed=.*'), wanted mail_removed=200)"
fi

if grep -q '^structure=.*Content-Type: multipart/alternative,Content-Type: text/plain,Content-Type: text/html,' <<<"${V3_MAILER_OUTPUT_STRING}"; then
    check_pass "the message is multipart/alternative, a plain part then an html part"
else
    check_fail "the message is not a plain and an html alternative ($(printf '%s' "${V3_MAILER_OUTPUT_STRING}" | grep -o '^structure=.*'))"
fi

check_section_end "V3 MAILER SEND" "${TAG_VALIDATE}" "e2e"

check_section_start "V3 TWO-FACTOR RELEASE" "${TAG_VALIDATE}" "e2e"

V3_TWO_FACTOR_CASCADE_COUNT_STRING="$(e2e_mysql_scalar "melody_example_v3" "SELECT COUNT(*) FROM information_schema.REFERENTIAL_CONSTRAINTS WHERE CONSTRAINT_SCHEMA = 'melody_example_v3' AND TABLE_NAME = 'melody_example_v3_two_factor' AND REFERENCED_TABLE_NAME = 'melody_example_v3_user' AND DELETE_RULE = 'CASCADE'")"
if [[ "1" = "${V3_TWO_FACTOR_CASCADE_COUNT_STRING}" ]]; then
    check_pass "the v3 two-factor table cascades its rows with the account they were enrolled for (foreign key read out of information_schema after the reset)"
else
    check_fail "the v3 two-factor table declares ${V3_TWO_FACTOR_CASCADE_COUNT_STRING:-<no answer>} cascading keys onto the user table, wanted exactly one"
fi

check_section_end "V3 TWO-FACTOR RELEASE" "${TAG_VALIDATE}" "e2e"

check_section_start "V3 EXCHANGE RATES" "${TAG_VALIDATE}" "e2e"

V3_RATE_QUOTE_STATEMENT_STRING="SELECT CONCAT(rate, '@', DATE_FORMAT(rate_as_of, '%Y-%m-%dT%H:%i:%sZ')) FROM melody_example_v3_currency WHERE id = 'cur-usd'"

V3_SEEDED_QUOTE_STRING="$(e2e_mysql_scalar "melody_example_v3" "${V3_RATE_QUOTE_STATEMENT_STRING}")"
if [[ "1.1@2026-01-01T00:00:00Z" = "${V3_SEEDED_QUOTE_STRING}" ]]; then
    check_pass "the reset left the shipped quote in place (cur-usd ${V3_SEEDED_QUOTE_STRING})"
else
    check_fail "the reset left cur-usd quoted ${V3_SEEDED_QUOTE_STRING:-<no answer>}, wanted the shipped 1.1@2026-01-01T00:00:00Z"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . example:currency:refresh-rates 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
V3_REFRESH_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
if grep -qE '2026-09-07T09:00:00Z[[:space:]]*\|[[:space:]]*1[[:space:]]*\|[[:space:]]*3[[:space:]]*\|[[:space:]]*0' <<<"${V3_REFRESH_OUTPUT_STRING}"; then
    check_pass "example:currency:refresh-rates read the provider in one attempt and wrote all three quotes"
else
    check_fail "the refresh reported ${V3_REFRESH_OUTPUT_STRING:-<empty>}, wanted the provider's instant with attempts 1, updated 3, skipped 0"
fi

V3_REFRESHED_QUOTE_STRING="$(e2e_mysql_scalar "melody_example_v3" "${V3_RATE_QUOTE_STATEMENT_STRING}")"
if [[ "1.0842@2026-09-07T09:00:00Z" = "${V3_REFRESHED_QUOTE_STRING}" ]]; then
    check_pass "the provider's quote landed in the catalogue (cur-usd ${V3_REFRESHED_QUOTE_STRING}, read out of band)"
else
    check_fail "cur-usd is quoted ${V3_REFRESHED_QUOTE_STRING:-<no answer>}, wanted the provider's 1.0842@2026-09-07T09:00:00Z"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "wget -q -S -O /dev/null http://rates.melody.localhost.precision-soft.com/v1/latest 2>&1 | sed -n 's/^ *HTTP\/[0-9.]* \([0-9]*\).*/keyless=\1/p' | head -1
    wget -q -S -O /dev/null --header='x-api-key: not-the-key' http://rates.melody.localhost.precision-soft.com/v1/latest 2>&1 | sed -n 's/^ *HTTP\/[0-9.]* \([0-9]*\).*/wrong_key=\1/p' | head -1
    go run . debug:parameters --format json 2>/dev/null | tr -d ' \n\t' | grep -o '\"name\":\"RATES_API_KEY\"[^}]*' | head -1 | sed 's/^/key_entry=/'"
V3_RATES_KEY_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
V3_RATES_KEY_ENTRY_STRING="$(printf '%s' "${V3_RATES_KEY_STRING}" | sed -n 's/^key_entry=//p')"
if grep -qx 'keyless=401' <<<"${V3_RATES_KEY_STRING}" && grep -qx 'wrong_key=401' <<<"${V3_RATES_KEY_STRING}" \
    && grep -q '"value":"\*\*\*\*\*\*\*\*"' <<<"${V3_RATES_KEY_ENTRY_STRING}" \
    && grep -q '"isSecret":true' <<<"${V3_RATES_KEY_ENTRY_STRING}" \
    && ! grep -q 'e2e-rates-key-0001' <<<"${V3_RATES_KEY_ENTRY_STRING}"; then
    check_pass "the provider refuses its rates without the api key the refresh sent, and debug:parameters redacts RATES_API_KEY"
else
    check_fail "the rates api key did not hold: ${V3_RATES_KEY_STRING:-<empty>}"
fi

V3_PROVIDER_STAMP_STRING="$(e2e_mysql_scalar "melody_example_v3" "SELECT DATE_FORMAT(provider_rate_as_of, '%Y-%m-%dT%H:%i:%sZ') FROM melody_example_v3_currency WHERE id = 'cur-usd'")"
if [[ "2026-09-07T09:00:00Z" = "${V3_PROVIDER_STAMP_STRING}" ]]; then
    check_pass "the provider's own stamp landed beside the quote (cur-usd provider_rate_as_of ${V3_PROVIDER_STAMP_STRING}, read out of band)"
else
    check_fail "cur-usd carries the provider stamp ${V3_PROVIDER_STAMP_STRING:-<no answer>}, wanted 2026-09-07T09:00:00Z as the document wrote it"
fi

if grep -qE '\|[[:space:]]*\+0s[[:space:]]*\|?[[:space:]]*$' <<<"${V3_REFRESH_OUTPUT_STRING}"; then
    check_pass "example:currency:refresh-rates measured the provider's clock from its answer and found no offset"
else
    check_fail "the refresh reported ${V3_REFRESH_OUTPUT_STRING:-<empty>}, wanted a measured provider clock at +0s"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . example:currency:refresh-rates 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
V3_SECOND_REFRESH_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
if grep -qE '2026-09-07T09:00:00Z[[:space:]]*\|[[:space:]]*1[[:space:]]*\|[[:space:]]*0[[:space:]]*\|[[:space:]]*0[[:space:]]*\|[[:space:]]*3[[:space:]]*\|[[:space:]]*0[[:space:]]*\|[[:space:]]*0' <<<"${V3_SECOND_REFRESH_OUTPUT_STRING}"; then
    check_pass "a second refresh of an unmoved document reports UNCHANGED 3 and writes nothing"
else
    check_fail "the second refresh reported ${V3_SECOND_REFRESH_OUTPUT_STRING:-<empty>}, wanted updated 0, skipped 0, unchanged 3"
fi

V3_EXPORT_SINCE_STRING="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "set -o pipefail; go run . catalog:report:refresh 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
V3_EXPORT_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
V3_EXPORT_STATUS_INTEGER="${RUN_IN_DEV_STATUS_INTEGER}"
V3_EXPORT_EXPORTED_STRING="$(awk -F'|' '/^[0-9]{4}-[0-9]{2}-[0-9]{2}T/ && NF >= 5 {gsub(/[[:space:]]/, "", $4); print $4; exit}' <<<"${V3_EXPORT_OUTPUT_STRING}")"
V3_EXPORT_ARCHIVED_STRING="$(awk -F'|' '/^[0-9]{4}-[0-9]{2}-[0-9]{2}T/ && NF >= 5 {gsub(/[[:space:]]/, "", $5); print $5; exit}' <<<"${V3_EXPORT_OUTPUT_STRING}")"
for _ in $(seq 1 10); do
    sleep 1
    V3_EXPORT_DELIVERED_INTEGER="$(docker_compose_no_log logs --no-log-prefix --since "${V3_EXPORT_SINCE_STRING}" load-balancer 2>/dev/null | grep -c '"POST /v1/report-sink HTTP/1.1" 2' || true)"
    [[ 1 -le "${V3_EXPORT_DELIVERED_INTEGER:-0}" ]] && break
done
if [[ "0" = "${V3_EXPORT_STATUS_INTEGER}" ]] && [[ "true" = "${V3_EXPORT_EXPORTED_STRING}" ]] \
    && [[ "true" = "${V3_EXPORT_ARCHIVED_STRING}" ]] && [[ 1 -le "${V3_EXPORT_DELIVERED_INTEGER:-0}" ]]; then
    check_pass "catalog:report:refresh pushed the reading to the configured sink: exit 0, EXPORTED true, ARCHIVED true, and the balancer answered the sink's POST"
else
    check_fail "the report refresh exited ${V3_EXPORT_STATUS_INTEGER:-<no status>} with EXPORTED ${V3_EXPORT_EXPORTED_STRING:-<none>}, ARCHIVED ${V3_EXPORT_ARCHIVED_STRING:-<none>} and ${V3_EXPORT_DELIVERED_INTEGER:-?} sink POST(s) answered 2xx, wanted 0, true, true and at least one (${V3_EXPORT_OUTPUT_STRING:-<empty>})"
fi

trap restore_example_env_local EXIT
move_example_env_local_aside

docker_compose_no_log exec -T "${E2E_SERVICE_NAME_STRING}" \
    bash -c "printf '%s\nRATES_BASE_URL=http://rates.melody.localhost.precision-soft.com/unavailable/\n' '${EXAMPLE_ENV_LOCAL_MARKER_STRING}' > ${EXAMPLE_ENV_LOCAL_PATH_STRING}" </dev/null

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . example:currency:refresh-rates >/dev/null 2>&1"
V3_REFRESH_FAILURE_STATUS_INTEGER="${RUN_IN_DEV_STATUS_INTEGER}"
if [[ "0" != "${V3_REFRESH_FAILURE_STATUS_INTEGER}" ]]; then
    check_pass "a provider that refuses every attempt exits the refresh non-zero (${V3_REFRESH_FAILURE_STATUS_INTEGER})"
else
    check_fail "the refresh exited zero over a provider that answered 503 to every attempt"
fi

V3_QUOTE_AFTER_FAILURE_STRING="$(e2e_mysql_scalar "melody_example_v3" "${V3_RATE_QUOTE_STATEMENT_STRING}")"
if [[ "${V3_REFRESHED_QUOTE_STRING}" = "${V3_QUOTE_AFTER_FAILURE_STRING}" ]]; then
    check_pass "a failed refresh left the quote untouched (cur-usd still ${V3_QUOTE_AFTER_FAILURE_STRING})"
else
    check_fail "a failed refresh moved cur-usd from ${V3_REFRESHED_QUOTE_STRING} to ${V3_QUOTE_AFTER_FAILURE_STRING:-<no answer>}"
fi

docker_compose_no_log exec -T "${E2E_SERVICE_NAME_STRING}" \
    bash -c "printf '%s\nRATES_BASE_URL=\n' '${EXAMPLE_ENV_LOCAL_MARKER_STRING}' > ${EXAMPLE_ENV_LOCAL_PATH_STRING}" </dev/null

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "set -o pipefail; go run . example:currency:refresh-rates 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
V3_UNCONFIGURED_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
V3_UNCONFIGURED_STATUS_INTEGER="${RUN_IN_DEV_STATUS_INTEGER}"
if [[ "0" = "${V3_UNCONFIGURED_STATUS_INTEGER}" ]] \
    && grep -q 'no rate provider is configured' <<<"${V3_UNCONFIGURED_OUTPUT_STRING}"; then
    check_pass "with no provider configured the refresh is a no-op that says so and exits zero"
else
    check_fail "an unconfigured refresh exited ${V3_UNCONFIGURED_STATUS_INTEGER:-<no status>} saying ${V3_UNCONFIGURED_OUTPUT_STRING:-<empty>}"
fi

docker_compose_no_log exec -T "${E2E_SERVICE_NAME_STRING}" \
    bash -c "printf '%s\nAPP_REPORTING_EXPORT_ENDPOINT=http://rates.melody.localhost.precision-soft.com/v1/moved-sink\n' '${EXAMPLE_ENV_LOCAL_MARKER_STRING}' > ${EXAMPLE_ENV_LOCAL_PATH_STRING}" </dev/null
V3_REDIRECT_SINCE_STRING="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "set -o pipefail; go run . catalog:report:refresh 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g' | grep '|'"
V3_REDIRECT_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
V3_REDIRECT_STATUS_INTEGER="${RUN_IN_DEV_STATUS_INTEGER}"
for _ in $(seq 1 10); do
    sleep 1
    V3_REDIRECT_BALANCER_LOG_STRING="$(docker_compose_no_log logs --no-log-prefix --since "${V3_REDIRECT_SINCE_STRING}" load-balancer 2>/dev/null | grep -E '"POST /v1/(moved-sink|report-sink) ' || true)"
    [[ "" != "${V3_REDIRECT_BALANCER_LOG_STRING}" ]] && break
done
# read once more: a followed redirect reaches the log after the 307 that ended the wait
sleep 1
V3_REDIRECT_BALANCER_LOG_STRING="$(docker_compose_no_log logs --no-log-prefix --since "${V3_REDIRECT_SINCE_STRING}" load-balancer 2>/dev/null | grep -E '"POST /v1/(moved-sink|report-sink) ' || true)"
V3_REDIRECT_ANSWERED_INTEGER="$(printf '%s\n' "${V3_REDIRECT_BALANCER_LOG_STRING}" | grep -c '"POST /v1/moved-sink HTTP/1.1" 307 ' || true)"
V3_REDIRECT_FOLLOWED_INTEGER="$(printf '%s\n' "${V3_REDIRECT_BALANCER_LOG_STRING}" | grep -c '/v1/report-sink' || true)"
if [[ "0" != "${V3_REDIRECT_STATUS_INTEGER}" ]] && grep -qE '\|  false +\|' <<<"${V3_REDIRECT_OUTPUT_STRING}" \
    && [[ "1" == "${V3_REDIRECT_ANSWERED_INTEGER}" ]] && [[ "0" == "${V3_REDIRECT_FOLLOWED_INTEGER}" ]]; then
    check_pass "an export answered with a 307 is refused, not followed: the refresh fails with EXPORTED false and the balancer saw no request to the sink it redirected to"
else
    check_fail "the redirected export was not refused (status ${V3_REDIRECT_STATUS_INTEGER}, output ${V3_REDIRECT_OUTPUT_STRING:-<empty>}, balancer 307s ${V3_REDIRECT_ANSWERED_INTEGER:-?}, sink requests ${V3_REDIRECT_FOLLOWED_INTEGER:-?})"
fi

restore_example_env_local

check_section_end "V3 EXCHANGE RATES" "${TAG_VALIDATE}" "e2e"

check_section_start "V3 READING ARCHIVE" "${TAG_VALIDATE}" "e2e"

V3_ARCHIVE_DATABASE_STRING="melody_example_v3"
V3_ARCHIVE_COUNT_STATEMENT_STRING="SELECT COUNT(*) FROM melody_example_v3_catalog_reading"

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . db:archive:migrate >/dev/null 2>&1; echo status=\$?"
if grep -q 'status=0' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v3 db:archive:migrate answers success over the set the archive provider already applied"
else
    check_fail "v3 db:archive:migrate failed (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . db:archive:status --format=json 2>/dev/null"
V3_ARCHIVE_STATUS_JSON_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
if grep -q '"20260907100001' <<<"${V3_ARCHIVE_STATUS_JSON_STRING}"; then
    check_pass "v3 db:archive:status names the archive's own set"
else
    check_fail "v3 db:archive:status did not name the archive set (${V3_ARCHIVE_STATUS_JSON_STRING:-<empty>})"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "go run . db:status --format=json 2>/dev/null"
if grep -q '"database":"melody_example_v3"' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "v3 db:status still names the catalogue database, so the base family kept its manager"
else
    check_fail "v3 db:status no longer names the catalogue database (${RUN_IN_DEV_OUTPUT_STRING:-<empty>})"
fi

V3_ARCHIVE_COUNT_BEFORE_STRING="$(e2e_pgsql_scalar "${V3_ARCHIVE_DATABASE_STRING}" "${V3_ARCHIVE_COUNT_STATEMENT_STRING}")"

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "set -o pipefail; go run . catalog:report:refresh 2>/dev/null | sed 's/\x1b\[[0-9;]*m//g'"
V3_ARCHIVE_REFRESH_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
V3_ARCHIVE_COUNT_AFTER_STRING="$(e2e_pgsql_scalar "${V3_ARCHIVE_DATABASE_STRING}" "${V3_ARCHIVE_COUNT_STATEMENT_STRING}")"

if [[ "$(( ${V3_ARCHIVE_COUNT_BEFORE_STRING:-0} + 1 ))" = "${V3_ARCHIVE_COUNT_AFTER_STRING:-0}" ]]; then
    check_pass "catalog:report:refresh added exactly one reading to the archive (${V3_ARCHIVE_COUNT_BEFORE_STRING} -> ${V3_ARCHIVE_COUNT_AFTER_STRING})"
else
    check_fail "the refresh took the archive from ${V3_ARCHIVE_COUNT_BEFORE_STRING:-<no answer>} to ${V3_ARCHIVE_COUNT_AFTER_STRING:-<no answer>}, wanted exactly one more"
fi

if grep -qE 'ARCHIVED' <<<"${V3_ARCHIVE_REFRESH_OUTPUT_STRING}"; then
    check_pass "catalog:report:refresh reports what it did with the archive"
else
    check_fail "the refresh did not report an archive column (${V3_ARCHIVE_REFRESH_OUTPUT_STRING:-<empty>})"
fi

V3_ARCHIVE_AGREEMENT_STRING="$(e2e_pgsql_scalar "${V3_ARCHIVE_DATABASE_STRING}" "SELECT CASE WHEN payload LIKE '%recorded_at=' || to_char(taken_at AT TIME ZONE 'UTC', 'YYYY-MM-DD\"T\"HH24:MI:SS\"Z\"') THEN 'agree' ELSE 'differ' END FROM melody_example_v3_catalog_reading ORDER BY taken_at DESC LIMIT 1")"
if [[ "agree" = "${V3_ARCHIVE_AGREEMENT_STRING}" ]]; then
    check_pass "the archived row and the payload it carries name the same instant"
else
    check_fail "the archived row and its payload disagree on the instant (${V3_ARCHIVE_AGREEMENT_STRING:-<no answer>})"
fi

V3_ARCHIVE_HELD_BEFORE_STRING="$(e2e_pgsql_scalar "${V3_ARCHIVE_DATABASE_STRING}" "${V3_ARCHIVE_COUNT_STATEMENT_STRING}")"

if e2e_pgsql_advisory_lock_hold "${V3_ARCHIVE_DATABASE_STRING}" "example.catalog.reading.archive"; then
    run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "set -o pipefail; go run . catalog:report:refresh 2>&1 | sed 's/\x1b\[[0-9;]*m//g'; echo \"refresh_status=\$?\""
    V3_ARCHIVE_HELD_OUTPUT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
else
    V3_ARCHIVE_HELD_OUTPUT_STRING="the archive lock could not be held from outside"
fi
e2e_pgsql_advisory_lock_release "${V3_ARCHIVE_DATABASE_STRING}"

V3_ARCHIVE_HELD_AFTER_STRING="$(e2e_pgsql_scalar "${V3_ARCHIVE_DATABASE_STRING}" "${V3_ARCHIVE_COUNT_STATEMENT_STRING}")"
if [[ "" != "${V3_ARCHIVE_HELD_BEFORE_STRING}" && "${V3_ARCHIVE_HELD_BEFORE_STRING}" = "${V3_ARCHIVE_HELD_AFTER_STRING}" ]]; then
    check_pass "a refresh recorded nothing while another session held the archive lock (${V3_ARCHIVE_HELD_AFTER_STRING})"
else
    check_fail "a refresh under a held archive lock took the archive from ${V3_ARCHIVE_HELD_BEFORE_STRING:-<no answer>} to ${V3_ARCHIVE_HELD_AFTER_STRING:-<no answer>}, wanted no change"
fi

if grep -q 'another process is taking this reading' <<<"${V3_ARCHIVE_HELD_OUTPUT_STRING}" && grep -q 'refresh_status=0' <<<"${V3_ARCHIVE_HELD_OUTPUT_STRING}"; then
    check_pass "the refresh that lost the archive lock skipped its run and said another process was taking the reading"
else
    check_fail "the refresh under a held archive lock did not report it (${V3_ARCHIVE_HELD_OUTPUT_STRING:-<empty>})"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "wget -q -S -O /dev/null \"\${EXAMPLE_BASE_URL}/reports/api/history/\" 2>&1 | grep -m1 'HTTP/' || true"
if grep -q '401' <<<"${RUN_IN_DEV_OUTPUT_STRING}"; then
    check_pass "an anonymous caller is refused the archive listing"
else
    check_fail "the archive listing answered ${RUN_IN_DEV_OUTPUT_STRING:-<no answer>} to an anonymous caller, wanted 401"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "${EXAMPLE_SIGN_IN_SNIPPET}
    for QUERY in 'limit=1' 'limit=1&limit=5' ''; do
        COUNT=\$(wget -q -O- --header=\"\${SESSION_COOKIE_HEADER}\" --header='Accept: application/json' \"\${EXAMPLE_BASE_URL}/reports/api/history/?\${QUERY}\" 2>/dev/null | grep -o '\"product_count\"' | wc -l | tr -d ' ')
        echo \"readings_\$(printf '%s' \"\${QUERY:-none}\" | tr '=&' '__')=\${COUNT}\"
    done
    wget -q -S -O /dev/null --header=\"\${SESSION_COOKIE_HEADER}\" --header='Accept: application/json' \"\${EXAMPLE_BASE_URL}/reports/api/history/?limit=x\" 2>&1 | sed -n 's/^ *HTTP\/[0-9.]* \([0-9]*\).*/status_limit_x=\1/p' | head -1
${EXAMPLE_SIGN_OUT_SNIPPET}"
V3_HISTORY_LIMIT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
if grep -qx 'readings_limit_1=1' <<<"${V3_HISTORY_LIMIT_STRING}" \
    && grep -qx 'readings_limit_1_limit_5=1' <<<"${V3_HISTORY_LIMIT_STRING}" \
    && grep -qx 'status_limit_x=400' <<<"${V3_HISTORY_LIMIT_STRING}" \
    && [[ 2 -le "$(printf '%s' "${V3_HISTORY_LIMIT_STRING}" | grep -o '^readings_none=[0-9]*' | cut -d= -f2 || echo 0)" ]]; then
    check_pass "the archive listing honours ?limit=1, takes the first of a repeated limit and refuses ?limit=x with 400, where the bare listing holds more"
else
    check_fail "the archive listing's limit did not hold ($(printf '%s' "${V3_HISTORY_LIMIT_STRING}" | grep -o '^\(readings\|status\)_[a-z0-9_]*=[0-9]*' | tr '\n' ' '))"
fi

run_in_dev_capture "${EXAMPLE_DIRECTORY_STRING}" "${EXAMPLE_SIGN_IN_SNIPPET}
    wget -q -S -O /tmp/readings-export.csv --header=\"\${SESSION_COOKIE_HEADER}\" \"\${EXAMPLE_BASE_URL}/reports/api/export/?limit=2\" 2>/tmp/readings-export.headers
    sed -n 's/^ *HTTP\/[0-9.]* \([0-9]*\).*/export_status=\1/p' /tmp/readings-export.headers | head -1
    if grep -qi '^ *Content-Type: text/csv; charset=utf-8' /tmp/readings-export.headers; then echo export_csv=1; else echo export_csv=0; fi
    if grep -qiE '^ *Content-Disposition: attachment; filename=\"catalog-readings-[0-9]{4}-[0-9]{2}-[0-9]{2}\.csv\"' /tmp/readings-export.headers; then echo export_named=1; else echo export_named=0; fi
    if head -1 /tmp/readings-export.csv | grep -qx 'taken_at,headline,product_count,journal_count,payload'; then echo export_header=1; else echo export_header=0; fi
    echo \"export_rows=\$(grep -cE '^[0-9]{4}-[0-9]{2}-[0-9]{2}T' /tmp/readings-export.csv)\"
    HEADLINE=\$(wget -q -O- --header=\"\${SESSION_COOKIE_HEADER}\" --header='Accept: application/json' \"\${EXAMPLE_BASE_URL}/reports/api/history/?limit=1\" 2>/dev/null | grep -o '\"headline\":\"[^\"]*\"' | head -1 | cut -d'\"' -f4)
    if [ -n \"\${HEADLINE}\" ] && sed -n '2p' /tmp/readings-export.csv | grep -qF \"\${HEADLINE}\"; then echo export_same_newest=1; else echo export_same_newest=0; fi
    rm -f /tmp/readings-export.csv /tmp/readings-export.headers
${EXAMPLE_SIGN_OUT_SNIPPET}"
V3_EXPORT_STRING="${RUN_IN_DEV_OUTPUT_STRING}"
if grep -qx 'export_status=200' <<<"${V3_EXPORT_STRING}" \
    && grep -qx 'export_csv=1' <<<"${V3_EXPORT_STRING}" \
    && grep -qx 'export_named=1' <<<"${V3_EXPORT_STRING}" \
    && grep -qx 'export_header=1' <<<"${V3_EXPORT_STRING}" \
    && grep -qx 'export_rows=2' <<<"${V3_EXPORT_STRING}" \
    && grep -qx 'export_same_newest=1' <<<"${V3_EXPORT_STRING}"; then
    check_pass "the archive export answers ?limit=2 as a named csv attachment, a header and two rows, the newest reading the json listing's"
else
    check_fail "the archive export did not hold ($(printf '%s' "${V3_EXPORT_STRING}" | grep -o '^export_[a-z_]*=[0-9]*' | tr '\n' ' '))"
fi

check_section_end "V3 READING ARCHIVE" "${TAG_VALIDATE}" "e2e"

finish_checks "stack v3" "${EXPECTED_CHECK_COUNT_INTEGER}"
