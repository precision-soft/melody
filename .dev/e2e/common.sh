#!/usr/bin/env bash

if [[ "1" = "${MELODY_E2E_COMMON_SOURCED:-0}" ]]; then
    return 0
fi

MELODY_E2E_COMMON_SOURCED="1"
readonly MELODY_E2E_COMMON_SOURCED

E2E_DIRECTORY_STRING="$(cd -P "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPOSITORY_ROOT_DIRECTORY_STRING="$(cd -P "${E2E_DIRECTORY_STRING}/../.." && pwd)"

. "${REPOSITORY_ROOT_DIRECTORY_STRING}/.dev/utility.sh"

E2E_SERVICE_NAME_STRING="dev"
E2E_MYSQL_SERVICE_NAME_STRING="mysql"
E2E_POSTGRES_SERVICE_NAME_STRING="postgres"

E2E_EXAMPLE_MAJOR_NUMBER_LIST=(1 2 3 4)

E2E_EXAMPLE_POSTGRES_MAJOR_NUMBER_LIST=(1 3 4)

E2E_MYSQL_PROVISION_ATTEMPT_LIMIT_INTEGER=15

E2E_HARNESS_DIRECTORY_STRING="/app/.dev/e2e"
E2E_V4_LIBRARY_DIRECTORY_STRING="/app/.dev/e2e/v4lib"

EXAMPLE_DIRECTORY_V1_STRING="/app/.example"
EXAMPLE_DIRECTORY_V2_STRING="/app/v2/.example"
EXAMPLE_DIRECTORY_V3_STRING="/app/v3/.example"
EXAMPLE_DIRECTORY_V4_STRING="/app/v4/.example"

MELODY_E2E_MAJORS="${MELODY_E2E_MAJORS-1 2 3 4}"

e2e_example_directory() {
    local MAJOR_STRING="${1:?}"

    case "${MAJOR_STRING}" in
        1 | v1) printf '%s' "${EXAMPLE_DIRECTORY_V1_STRING}" ;;
        2 | v2) printf '%s' "${EXAMPLE_DIRECTORY_V2_STRING}" ;;
        3 | v3) printf '%s' "${EXAMPLE_DIRECTORY_V3_STRING}" ;;
        4 | v4) printf '%s' "${EXAMPLE_DIRECTORY_V4_STRING}" ;;
        *) fail "unknown melody major: ${MAJOR_STRING} (expected 1, 2, 3 or 4)" ;;
    esac
}

EXAMPLE_DIRECTORY_STRING="$(e2e_example_directory 3)"
EXAMPLE_ENV_LOCAL_PATH_STRING="${EXAMPLE_DIRECTORY_STRING}/.env.local"

REDIS_ADDRESS="${REDIS_ADDRESS-redis:6379}"
POSTGRES_DSN="${POSTGRES_DSN-postgres://melody:melody@postgres:5432/melody_test?sslmode=disable}"
AMQP_DSN="${AMQP_DSN-amqp://guest:guest@rabbitmq:5672/}"
MINIO_ENDPOINT="${MINIO_ENDPOINT-localstack:4566}"
MINIO_ACCESS_KEY="${MINIO_ACCESS_KEY-test}"
MINIO_SECRET_KEY="${MINIO_SECRET_KEY-test}"
SMTP_ADDRESS="${SMTP_ADDRESS-mailpit:1025}"
MAILPIT_API_URL="${MAILPIT_API_URL-http://mailpit:8025}"
EXAMPLE_BASE_URL="${EXAMPLE_BASE_URL-http://127.0.0.1:8080}"
EXAMPLE_LOAD_BALANCER_URL="${EXAMPLE_LOAD_BALANCER_URL-http://load-balancer:80}"
EXAMPLE_V4_BASE_URL="${EXAMPLE_V4_BASE_URL-http://dev-v4:8080}"
MYSQL_DSN="${MYSQL_DSN-melody:melody@tcp(mysql:3306)/melody_example_v3}"
PROMETHEUS_URL="${PROMETHEUS_URL-http://prometheus:9090}"

CHECK_FAILURE_COUNT_INTEGER=0
CHECK_EXECUTED_COUNT_INTEGER=0

CHECK_SECTION_FAILURE_BASELINE_INTEGER=0

RUN_IN_DEV_OUTPUT_STRING=""
RUN_IN_DEV_STATUS_INTEGER=0

e2e_hold_journal_rotation() {
    docker_compose_no_log exec -T "${E2E_SERVICE_NAME_STRING}" \
        sh -c "mkdir -p '${EXAMPLE_DIRECTORY_V3_STRING}/var/log' && touch '${EXAMPLE_DIRECTORY_V3_STRING}/var/log/.rotation-hold'" </dev/null
}

E2E_ROTATION_HOLD_SLEEP_STRING="sleep 7200"
E2E_ROTATION_HOLD_RELEASE_STRING='HOLD_PID=$(cat .rotation-hold.pid 2>/dev/null); case "${HOLD_PID}" in ""|*[!0-9]*) ;; *) [ "$(tr "\000" " " 2>/dev/null < "/proc/${HOLD_PID}/cmdline")" = "'"${E2E_ROTATION_HOLD_SLEEP_STRING}"' " ] && kill "${HOLD_PID}" 2>/dev/null ;; esac'

e2e_hold_v4_journal_rotation() {
    local LOG_DIRECTORY_STRING="${EXAMPLE_DIRECTORY_V4_STRING}/var/log"

    docker_compose_no_log exec -T "${E2E_SERVICE_NAME_STRING}" sh -c "
        cd '${LOG_DIRECTORY_STRING}' 2>/dev/null || exit 0
        ${E2E_ROTATION_HOLD_RELEASE_STRING}
        rm -f .rotation-hold.pid
        [ -f dev.log.lock ] || exit 0
        nohup sh -c 'exec 9<>dev.log.lock && flock 9 && echo \$\$ > .rotation-hold.pid && exec ${E2E_ROTATION_HOLD_SLEEP_STRING}' >/dev/null 2>&1 &
        for _ in \$(seq 1 50); do
            [ -s .rotation-hold.pid ] && exit 0
            sleep 0.1
        done
        exit 1" </dev/null || fail "the v4 journal rotation lock (${LOG_DIRECTORY_STRING}/dev.log.lock) was not taken within 5s"
}

e2e_release_v4_journal_rotation() {
    docker_compose_no_log exec -T "${E2E_SERVICE_NAME_STRING}" sh -c "
        cd '${EXAMPLE_DIRECTORY_V4_STRING}/var/log' 2>/dev/null || exit 0
        ${E2E_ROTATION_HOLD_RELEASE_STRING}
        rm -f .rotation-hold.pid" </dev/null
}

e2e_require_dev_service() {
    require_docker
    require_docker_daemon

    if ! docker_compose_service_exists "${E2E_SERVICE_NAME_STRING}"; then
        fail "missing docker compose service: ${E2E_SERVICE_NAME_STRING}"
    fi

    ensure_service_running "${E2E_SERVICE_NAME_STRING}"

    e2e_hold_journal_rotation

    e2e_ensure_example_databases
    e2e_ensure_example_postgres_databases
}

e2e_ensure_example_databases() {
    if [[ "" = "${MYSQL_DSN}" ]]; then
        info "MYSQL_DSN is cleared, so the per-major example databases were not provisioned"

        return 0
    fi

    if [[ "" = "$(docker_compose_no_log --profile all ps -q "${E2E_MYSQL_SERVICE_NAME_STRING}" 2>/dev/null || true)" ]]; then
        info "service ${E2E_MYSQL_SERVICE_NAME_STRING} is not running [starting]"
        docker_compose --profile all up -d "${E2E_MYSQL_SERVICE_NAME_STRING}"
    fi

    local STATEMENT_STRING=""
    local MAJOR_STRING
    for MAJOR_STRING in "${E2E_EXAMPLE_MAJOR_NUMBER_LIST[@]}"; do
        STATEMENT_STRING="${STATEMENT_STRING}CREATE DATABASE IF NOT EXISTS \`melody_example_v${MAJOR_STRING}\` CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci; "
    done
    STATEMENT_STRING="${STATEMENT_STRING}GRANT ALL PRIVILEGES ON \`melody\\_example\\_%\`.* TO 'melody'@'%'; FLUSH PRIVILEGES;"

    local ATTEMPT_INTEGER=0
    while true; do
        if docker_compose_no_log --profile all exec -T "${E2E_MYSQL_SERVICE_NAME_STRING}" \
            mysql -uroot -proot --batch --skip-column-names -e "${STATEMENT_STRING}" </dev/null >/dev/null 2>&1; then
            return 0
        fi

        ATTEMPT_INTEGER=$((ATTEMPT_INTEGER + 1))
        if [[ "${ATTEMPT_INTEGER}" -ge "${E2E_MYSQL_PROVISION_ATTEMPT_LIMIT_INTEGER}" ]]; then
            fail "could not create the per-major example databases on the ${E2E_MYSQL_SERVICE_NAME_STRING} service after ${ATTEMPT_INTEGER} attempts"
        fi

        sleep 2
    done
}

e2e_mysql_scalar() {
    local DATABASE_STRING="${1:?}"
    local STATEMENT_STRING="${2:?}"

    docker_compose_no_log --profile all exec -T "${E2E_MYSQL_SERVICE_NAME_STRING}" \
        mysql -uroot -proot --batch --skip-column-names -D "${DATABASE_STRING}" -e "${STATEMENT_STRING}" \
        </dev/null 2>/dev/null | tr -d '\r\n' || true
}

e2e_ensure_example_postgres_databases() {
    if [[ "" = "${POSTGRES_DSN}" ]]; then
        info "POSTGRES_DSN is cleared, so the per-major example postgres databases were not provisioned"

        return 0
    fi

    if [[ "" = "$(docker_compose_no_log --profile all ps -q "${E2E_POSTGRES_SERVICE_NAME_STRING}" 2>/dev/null || true)" ]]; then
        info "service ${E2E_POSTGRES_SERVICE_NAME_STRING} is not running [starting]"
        docker_compose --profile all up -d "${E2E_POSTGRES_SERVICE_NAME_STRING}"
    fi

    local STATEMENT_STRING=""
    local MAJOR_STRING
    for MAJOR_STRING in "${E2E_EXAMPLE_POSTGRES_MAJOR_NUMBER_LIST[@]}"; do
        STATEMENT_STRING="${STATEMENT_STRING}SELECT 'CREATE DATABASE melody_example_v${MAJOR_STRING} OWNER melody' WHERE NOT EXISTS (SELECT FROM pg_database WHERE datname = 'melody_example_v${MAJOR_STRING}');"$'\n'"\\gexec"$'\n'
    done

    local ATTEMPT_INTEGER=0
    while true; do
        if printf '%s' "${STATEMENT_STRING}" | docker_compose_no_log --profile all exec -T "${E2E_POSTGRES_SERVICE_NAME_STRING}" \
            psql -U melody -d postgres -v ON_ERROR_STOP=1 >/dev/null 2>&1; then
            return 0
        fi

        ATTEMPT_INTEGER=$((ATTEMPT_INTEGER + 1))
        if [[ "${ATTEMPT_INTEGER}" -ge "${E2E_MYSQL_PROVISION_ATTEMPT_LIMIT_INTEGER}" ]]; then
            fail "could not create the per-major example databases on the ${E2E_POSTGRES_SERVICE_NAME_STRING} service after ${ATTEMPT_INTEGER} attempts"
        fi

        sleep 2
    done
}

e2e_pgsql_scalar() {
    local DATABASE_STRING="${1:?}"
    local STATEMENT_STRING="${2:?}"

    docker_compose_no_log --profile all exec -T "${E2E_POSTGRES_SERVICE_NAME_STRING}" \
        psql -U melody -d "${DATABASE_STRING}" --tuples-only --no-align -c "${STATEMENT_STRING}" \
        </dev/null 2>/dev/null | tr -d '\r\n' || true
}

e2e_advisory_lock_key() {
    local LC_ALL=C
    local NAME_STRING="${1:?}"
    local HASH_INTEGER=$((0xcbf29ce484222325))
    local INDEX_INTEGER
    local BYTE_INTEGER
    local HIGH_INTEGER
    local LOW_INTEGER

    for ((INDEX_INTEGER = 0; INDEX_INTEGER < ${#NAME_STRING}; INDEX_INTEGER++)); do
        printf -v BYTE_INTEGER '%d' "'${NAME_STRING:INDEX_INTEGER:1}"
        HASH_INTEGER=$(((HASH_INTEGER ^ BYTE_INTEGER) * 0x100000001b3))
    done

    HIGH_INTEGER=$((HASH_INTEGER >> 32))
    LOW_INTEGER=$((((HASH_INTEGER & 0xffffffff) ^ 0x80000000) - 0x80000000))
    printf '%s, %s' "${HIGH_INTEGER}" "${LOW_INTEGER}"
}

e2e_pgsql_advisory_lock_hold() {
    local DATABASE_STRING="${1:?}"
    local NAME_STRING="${2:?}"
    local ATTEMPT_INTEGER

    # a run killed while it held the lock leaves its session behind
    e2e_pgsql_advisory_lock_release "${DATABASE_STRING}"

    docker_compose_no_log --profile all exec -T -e PGAPPNAME="e2e-lock-holder ${DATABASE_STRING}" "${E2E_POSTGRES_SERVICE_NAME_STRING}" \
        psql -U melody -d "${DATABASE_STRING}" -c "SELECT pg_advisory_lock($(e2e_advisory_lock_key "${NAME_STRING}"))" -c "SELECT pg_sleep(300)" \
        </dev/null >/dev/null 2>&1 8>&- &

    for ATTEMPT_INTEGER in $(seq 1 50); do
        if [[ "1" = "$(e2e_pgsql_scalar "${DATABASE_STRING}" "SELECT COUNT(*) FROM pg_locks JOIN pg_stat_activity USING (pid) WHERE locktype = 'advisory' AND granted AND application_name = 'e2e-lock-holder ${DATABASE_STRING}'")" ]]; then
            return 0
        fi

        sleep 0.2
    done

    return 1
}

e2e_pgsql_advisory_lock_release() {
    local DATABASE_STRING="${1:?}"

    e2e_pgsql_scalar "${DATABASE_STRING}" "SELECT COUNT(pg_terminate_backend(pid)) FROM pg_stat_activity WHERE application_name = 'e2e-lock-holder ${DATABASE_STRING}'" >/dev/null
}

e2e_dev_command() {
    local DIRECTORY_STRING="${1:?}"
    local COMMAND_STRING="${2:?}"

    printf '%s' \
        "export PATH=/usr/local/go/bin:\$PATH" \
        " GOWORK=off" \
        " REDIS_ADDRESS='${REDIS_ADDRESS}'" \
        " POSTGRES_DSN='${POSTGRES_DSN}'" \
        " AMQP_DSN='${AMQP_DSN}'" \
        " MINIO_ENDPOINT='${MINIO_ENDPOINT}'" \
        " MINIO_ACCESS_KEY='${MINIO_ACCESS_KEY}'" \
        " MINIO_SECRET_KEY='${MINIO_SECRET_KEY}'" \
        " SMTP_ADDRESS='${SMTP_ADDRESS}'" \
        " MAILPIT_API_URL='${MAILPIT_API_URL}'" \
        " EXAMPLE_BASE_URL='${EXAMPLE_BASE_URL}'" \
        " EXAMPLE_LOAD_BALANCER_URL='${EXAMPLE_LOAD_BALANCER_URL}'" \
        " EXAMPLE_V4_BASE_URL='${EXAMPLE_V4_BASE_URL}'" \
        " MYSQL_DSN='${MYSQL_DSN}'" \
        " PROMETHEUS_URL='${PROMETHEUS_URL}'" \
        " MELODY_E2E_MAJORS='${MELODY_E2E_MAJORS}'" \
        " E2E_SLOW='${E2E_SLOW:-}'" \
        "; cd ${DIRECTORY_STRING} || exit 1; ${COMMAND_STRING}"
}

run_in_dev() {
    local DIRECTORY_STRING="${1:?}"
    local COMMAND_STRING="${2:?}"

    run_in_service_shell "${E2E_SERVICE_NAME_STRING}" "$(e2e_dev_command "${DIRECTORY_STRING}" "${COMMAND_STRING}")"
}

run_in_dev_capture() {
    local DIRECTORY_STRING="${1:?}"
    local COMMAND_STRING="${2:?}"

    RUN_IN_DEV_OUTPUT_STRING=""
    RUN_IN_DEV_STATUS_INTEGER=0

    if RUN_IN_DEV_OUTPUT_STRING="$(
        docker_compose_no_log exec -T "${E2E_SERVICE_NAME_STRING}" bash -c \
            "$(e2e_dev_command "${DIRECTORY_STRING}" "${COMMAND_STRING}")" </dev/null
    )"; then
        RUN_IN_DEV_STATUS_INTEGER=0
    else
        RUN_IN_DEV_STATUS_INTEGER=$?
    fi
}

check_pass() {
    printf 'PASS  %s\n' "${1}"
    CHECK_EXECUTED_COUNT_INTEGER="$((CHECK_EXECUTED_COUNT_INTEGER + 1))"
}

check_fail() {
    printf 'FAIL  %s\n' "${1}" >&2
    CHECK_FAILURE_COUNT_INTEGER="$((CHECK_FAILURE_COUNT_INTEGER + 1))"
    CHECK_EXECUTED_COUNT_INTEGER="$((CHECK_EXECUTED_COUNT_INTEGER + 1))"
}

check_section_start() {
    CHECK_SECTION_FAILURE_BASELINE_INTEGER="${CHECK_FAILURE_COUNT_INTEGER}"

    section_start "$@"
}

check_section_end() {
    local TITLE_STRING="${1:?}"
    shift

    local STATUS_STRING="success"
    if [[ ${CHECK_FAILURE_COUNT_INTEGER} -gt ${CHECK_SECTION_FAILURE_BASELINE_INTEGER} ]]; then
        STATUS_STRING="failure"
    fi

    section_end "${TITLE_STRING}" "${STATUS_STRING}" "$@"
}

finish_checks() {
    local LABEL_STRING="${1:?}"
    local EXPECTED_COUNT_INTEGER="${2:-}"

    if [[ "" != "${EXPECTED_COUNT_INTEGER}" && ${EXPECTED_COUNT_INTEGER} -ne ${CHECK_EXECUTED_COUNT_INTEGER} ]]; then
        check_fail "the run executed ${CHECK_EXECUTED_COUNT_INTEGER} ${LABEL_STRING} check(s), expected ${EXPECTED_COUNT_INTEGER} — a check block was skipped, removed or added (update the expected count in the same change)"
    fi

    if [[ 0 -lt ${CHECK_FAILURE_COUNT_INTEGER} ]]; then
        fail "${CHECK_FAILURE_COUNT_INTEGER} ${LABEL_STRING} check(s) failed"
    fi

    printf '\nALL %s CHECKS PASSED (%s of %s)\n' \
        "$(utility_to_upper "${LABEL_STRING}")" "${CHECK_EXECUTED_COUNT_INTEGER}" "${EXPECTED_COUNT_INTEGER:-${CHECK_EXECUTED_COUNT_INTEGER}}"
}
