#!/bin/bash
set -e

source ${HOME}/.profile

export PATH="/usr/local/go/bin:/usr/local/bin:${PATH}"

cd ${WORKDIR}

mkdir -p /go/pkg/mod
mkdir -p /go/cache/go-build
touch ${HOME}/.bash_history

for EXAMPLE in "${WORKDIR}.example" "${WORKDIR}v2/.example" "${WORKDIR}v3/.example" "${WORKDIR}v4/.example"; do
    [[ -f "${EXAMPLE}/assets/sync-icons.mjs" ]] || continue
    command -v node >/dev/null 2>&1 || continue
    ( cd "${EXAMPLE}/assets" && node sync-icons.mjs ) >/dev/null 2>&1 \
        && echo "[melody-dev] icons synced into ${EXAMPLE#${WORKDIR}}" \
        || echo "[melody-dev] icon sync FAILED for ${EXAMPLE#${WORKDIR}}; the pages will 404 on favicon and logo"
done

bash "${WORKDIR}.dev/generate.sh" \
    && echo "[melody-dev] generated files written" \
    || echo "[melody-dev] generating the uncommitted files FAILED; the v3 and v4 examples do not compile without their generated wiring"

REFLEX_ENABLED="${MELODY_DEV_REFLEX_ENABLED:-1}"
EXAMPLE_DIR="${MELODY_DEV_EXAMPLE_DIR:-${WORKDIR}v3/.example}"
RUN_COMMAND="${MELODY_DEV_RUN_COMMAND:-go run .}"

if [[ "" = "${RUN_COMMAND}" ]] || [[ ! -d "${EXAMPLE_DIR}" ]]; then
    echo "[melody-dev] no example to run (run command empty or '${EXAMPLE_DIR}' missing); idling"
    exec sleep infinity
fi

cd "${EXAMPLE_DIR}"

LOG_ROTATE_BYTES="${MELODY_DEV_LOG_ROTATE_BYTES:-0}"
LOG_FILE="${MELODY_DEV_LOG_FILE:-${EXAMPLE_DIR}/var/log/dev.log}"
LOG_ROTATE_HOLD_FILE="$(dirname "${LOG_FILE}")/.rotation-hold"
EXAMPLE_BINARY_NAME="$(basename "${EXAMPLE_DIR}")"
EXAMPLE_BINARY_NAME="${EXAMPLE_BINARY_NAME:0:15}"

serving_process_id() {
    local candidate
    local run_process_id
    local child_process_id
    for candidate in /proc/[0-9]*; do
        [[ "${RUN_COMMAND} " = "$(tr '\0' ' ' <"${candidate}/cmdline" 2>/dev/null)" ]] || continue
        [[ "${EXAMPLE_DIR}" = "$(readlink "${candidate}/cwd" 2>/dev/null)" ]] || continue
        run_process_id="${candidate#/proc/}"
        for child_process_id in $(pgrep -P "${run_process_id}"); do
            [[ "${EXAMPLE_BINARY_NAME}" = "$(cat "/proc/${child_process_id}/comm" 2>/dev/null)" ]] || continue
            echo "${child_process_id}"
            return 0
        done
        return 0
    done
}

if [[ "${LOG_ROTATE_BYTES}" =~ ^[0-9]+$ ]] && [[ 0 -lt "${LOG_ROTATE_BYTES}" ]]; then
    (
        set +e
        while true; do
            sleep 30
            [[ -f "${LOG_FILE}" ]] || continue
            [[ "${LOG_ROTATE_BYTES}" -lt "$(stat -c %s "${LOG_FILE}")" ]] || continue
            [[ -z "$(find "${LOG_ROTATE_HOLD_FILE}" -mmin -120 2>/dev/null)" ]] || continue
            serving_pid="$(serving_process_id)"
            [[ -n "${serving_pid}" ]] || continue
            mv -f "${LOG_FILE}" "${LOG_FILE}.1" || continue
            (set -o noclobber; : >"${LOG_FILE}") 2>/dev/null
            chown "$(stat -c %u:%g "${LOG_FILE}.1")" "${LOG_FILE}" \
                || echo "[melody-dev] journal recreated but its owner could not be set; ${LOG_FILE} stays owned by root"
            kill -HUP "${serving_pid}" \
                && echo "[melody-dev] journal rotated past ${LOG_ROTATE_BYTES} bytes ($(date '+%H:%M:%S')); ${LOG_FILE}.1 holds the previous one" \
                || echo "[melody-dev] journal renamed but process ${serving_pid} did not take SIGHUP; the example's next start opens a fresh ${LOG_FILE}"
        done
    ) &
    echo "[melody-dev] journal rotation armed at ${LOG_ROTATE_BYTES} bytes for ${LOG_FILE}"
fi

if [[ -f "assets/package.json" ]] && command -v npm >/dev/null 2>&1; then
    echo "[melody-dev] building example frontend bundle"
    (
        cd assets
        [[ -d node_modules ]] || npm ci --no-audit --no-fund
        npm run build
    ) && echo "[melody-dev] frontend bundle built" \
        || echo "[melody-dev] frontend bundle build FAILED; public/assets/app.js is absent and the browser interface will not work"

    if [[ "1" = "${REFLEX_ENABLED}" ]]; then
        (
            cd assets
            last=""
            while true; do
                current="$(cat ./*.ts 2>/dev/null | md5sum)"
                if [[ "${current}" != "${last}" ]]; then
                    if [[ -n "${last}" ]]; then
                        npm run build >/dev/null 2>&1 \
                            && echo "[melody-dev] frontend bundle rebuilt ($(date '+%H:%M:%S'))"
                    fi
                    last="${current}"
                fi
                sleep 1
            done
        ) &
        echo "[melody-dev] polling example frontend .ts for changes"
    fi
fi

if [[ "1" = "${REFLEX_ENABLED}" ]] && command -v reflex >/dev/null 2>&1; then
    echo "[melody-dev] reflex hot-reload watching ${EXAMPLE_DIR}"
    echo "[melody-dev] running: ${RUN_COMMAND}"
    exec reflex -s --all -r '\.go$|\.html$|\.css$|\.js$|\.svg$|(^|/)\.env(\..*)?$|\.ya?ml$|\.json$|\.toml$' -G '.git/' -R '(^|/)var/' -G 'public/assets/app.js' -- bash -c "
        export PATH=\"/usr/local/go/bin:/usr/local/bin:\${PATH}\"
        echo ''
        echo \"[melody-dev] rebuild triggered \$(date '+%Y-%m-%d %H:%M:%S')\"
        trap 'exit 0' TERM INT
        while true; do
            ${RUN_COMMAND}
            echo \"[melody-dev] example exited (status \$?); restarting in 2s\"
            sleep 2
        done
    "
fi

echo "[melody-dev] reflex disabled; running with a restart supervisor: ${RUN_COMMAND}"
exec bash -c "
    export PATH=\"/usr/local/go/bin:/usr/local/bin:\${PATH}\"
    child=0
    trap 'kill -TERM \"\${child}\" 2>/dev/null; wait \"\${child}\" 2>/dev/null; exit 0' TERM INT
    while true; do
        ${RUN_COMMAND} &
        child=\$!
        wait \"\${child}\"
        echo \"[melody-dev] example exited (status \$?); restarting in 2s\"
        sleep 2
    done
"
