#!/usr/bin/env bash

set -euo pipefail
IFS=$'\n\t'

REPOSITORY_ROOT_DIRECTORY_STRING="$(git -C "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")" rev-parse --show-toplevel 2>/dev/null || true)"
if [[ "" = "${REPOSITORY_ROOT_DIRECTORY_STRING}" ]]; then
    SCRIPT_DIRECTORY_STRING="$(cd -P "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
    DEV_DIRECTORY_STRING="$(cd -P "${SCRIPT_DIRECTORY_STRING}/.." && pwd)"
    REPOSITORY_ROOT_DIRECTORY_STRING="$(cd -P "${DEV_DIRECTORY_STRING}/.." && pwd)"
fi

. "${REPOSITORY_ROOT_DIRECTORY_STRING}/.dev/utility.sh"

cd "${REPOSITORY_ROOT_DIRECTORY_STRING}"

REPORT_BOOLEAN="false"
LIST_BOOLEAN="false"
REQUESTED_MODULE_LIST_STRING=""
while [[ 0 -lt $# ]]; do
    case "${1}" in
        --report) REPORT_BOOLEAN="true" ;;
        --list) LIST_BOOLEAN="true" ;;
        --module)
            if [[ "" = "${2-}" ]]; then
                fail "--module takes a module directory relative to the repository root"
            fi
            REQUESTED_MODULE_LIST_STRING="${REQUESTED_MODULE_LIST_STRING}${2}"$'\n'
            shift
            ;;
        *) fail "unknown flag: ${1}" ;;
    esac
    shift
done

if [[ "" != "${REQUESTED_MODULE_LIST_STRING}" && ( "true" = "${REPORT_BOOLEAN}" || "true" = "${LIST_BOOLEAN}" ) ]]; then
    fail "--module goes with neither --report nor --list: both answer for every module"
fi

SERVICE_NAME_STRING="dev"
CONTAINER_ROOT_PATH="/app"
BASELINE_FILE_PATH="${REPOSITORY_ROOT_DIRECTORY_STRING}/.dev/validate/compatibility.baseline"

BASELINE_MODULE_LIST=()
BASELINE_CLASS_LIST=()
BASELINE_SYMBOL_LIST=()
if [[ -f "${BASELINE_FILE_PATH}" ]]; then
    while IFS= read -r BASELINE_LINE_STRING; do
        case "${BASELINE_LINE_STRING}" in
            ''|'#'*) continue ;;
        esac
        BASELINE_MODULE_STRING="$(printf '%s' "${BASELINE_LINE_STRING}" | cut -d'~' -f1 | sed 's/^ *//; s/ *$//')"
        BASELINE_CLASS_STRING="$(printf '%s' "${BASELINE_LINE_STRING}" | cut -d'~' -f2 | sed 's/^ *//; s/ *$//')"
        BASELINE_SYMBOL_STRING="$(printf '%s' "${BASELINE_LINE_STRING}" | cut -d'~' -f3 | sed 's/^ *//; s/ *$//')"
        BASELINE_REASON_STRING="$(printf '%s' "${BASELINE_LINE_STRING}" | cut -d'~' -f4- | sed 's/^ *//; s/ *$//')"
        if [[ "" = "${BASELINE_MODULE_STRING}" || "" = "${BASELINE_CLASS_STRING}" || "" = "${BASELINE_SYMBOL_STRING}" || "" = "${BASELINE_REASON_STRING}" ]]; then
            fail "malformed baseline line (module ~ class ~ symbols ~ reason, all mandatory): ${BASELINE_LINE_STRING}"
        fi
        if [[ "ahead" != "${BASELINE_CLASS_STRING}" && "contract" != "${BASELINE_CLASS_STRING}" ]]; then
            fail "unknown class '${BASELINE_CLASS_STRING}' in baseline line (expected ahead or contract): ${BASELINE_LINE_STRING}"
        fi
        case "${BASELINE_MODULE_STRING}${BASELINE_SYMBOL_STRING}" in
            *'*'*) fail "wildcard refused in baseline line: ${BASELINE_LINE_STRING}" ;;
        esac
        for EXISTING_INDEX_NUMBER in "${!BASELINE_MODULE_LIST[@]}"; do
            if [[ "${BASELINE_MODULE_LIST[${EXISTING_INDEX_NUMBER}]}" = "${BASELINE_MODULE_STRING}" ]]; then
                fail "duplicate baseline row for ${BASELINE_MODULE_STRING} — one module has one failure and one decision, and a second row would be read by nothing: ${BASELINE_LINE_STRING}"
            fi
        done
        BASELINE_MODULE_LIST+=("${BASELINE_MODULE_STRING}")
        BASELINE_CLASS_LIST+=("${BASELINE_CLASS_STRING}")
        BASELINE_SYMBOL_LIST+=("${BASELINE_SYMBOL_STRING}")
    done < "${BASELINE_FILE_PATH}"
fi

get_integration_module_relative_path_list() {
    {
        local INTEGRATION_ROOT_STRING
        for INTEGRATION_ROOT_STRING in "${REPOSITORY_ROOT_DIRECTORY_STRING}/integrations" "${REPOSITORY_ROOT_DIRECTORY_STRING}"/v[0-9]*/integrations; do
            if [[ -d "${INTEGRATION_ROOT_STRING}" ]]; then
                find "${INTEGRATION_ROOT_STRING}" -maxdepth 5 -name go.mod -print 2>/dev/null |
                    while IFS= read -r GO_MOD_PATH_STRING; do
                        if [[ "" = "${GO_MOD_PATH_STRING}" ]]; then
                            continue
                        fi
                        local MODULE_DIRECTORY_STRING
                        MODULE_DIRECTORY_STRING="$(dirname "${GO_MOD_PATH_STRING}")"
                        printf '%s\n' "${MODULE_DIRECTORY_STRING#${REPOSITORY_ROOT_DIRECTORY_STRING}/}"
                    done
            fi
        done
    } | sort -u
}

DISCOVERED_MODULE_LIST_STRING="$(get_integration_module_relative_path_list)"
DISCOVERED_MODULE_COUNT_NUMBER="$(grep -c . <<<"${DISCOVERED_MODULE_LIST_STRING}" || true)"

if [[ 0 -eq "${DISCOVERED_MODULE_COUNT_NUMBER}" ]]; then
    fail "no integration module found to build — an empty module list here would report a pass over nothing"
fi

if [[ "true" = "${LIST_BOOLEAN}" ]]; then
    printf '%s\n' "${DISCOVERED_MODULE_LIST_STRING}"
    exit 0
fi

SELECTED_MODULE_LIST_STRING="${DISCOVERED_MODULE_LIST_STRING}"
if [[ "" != "${REQUESTED_MODULE_LIST_STRING}" ]]; then
    SELECTED_MODULE_LIST_STRING="$(select_requested_module_list "${REQUESTED_MODULE_LIST_STRING}" <<<"${DISCOVERED_MODULE_LIST_STRING}")"
fi

MODULE_RELATIVE_PATH_LIST=()
while IFS= read -r MODULE_RELATIVE_PATH_STRING; do
    if [[ "" = "${MODULE_RELATIVE_PATH_STRING}" ]]; then
        continue
    fi
    MODULE_RELATIVE_PATH_LIST+=("${MODULE_RELATIVE_PATH_STRING}")
done <<<"${SELECTED_MODULE_LIST_STRING}"

acquire_validation_lock

require_docker
require_docker_daemon

if ! docker_compose_service_exists "${SERVICE_NAME_STRING}"; then
    fail "missing docker compose service: ${SERVICE_NAME_STRING}"
fi

ensure_service_running "${SERVICE_NAME_STRING}"


RELEASED_MODULE_PATH_LIST_STRING="$(released_melody_module_path_list "${REPOSITORY_ROOT_DIRECTORY_STRING}")"
if [[ "" = "${RELEASED_MODULE_PATH_LIST_STRING}" ]]; then
    fail "no released melody major was read from the tags — without them every pin would read as unreleased and the band would skip everything"
fi

BUILD_OUTPUT_STRING="$(
    docker_compose_no_log exec -T -e "MELODY_RELEASED_MODULE_PATH_LIST=${RELEASED_MODULE_PATH_LIST_STRING}" "${SERVICE_NAME_STRING}" sh -s -- "${MODULE_RELATIVE_PATH_LIST[@]}" <<'CONTAINER_SCRIPT'
set -u
TYPECHECK_BINARY="/tmp/melody-compatibility-typecheck"
TYPECHECK_BUILD_OUTPUT="$(cd /app/.dev/validate/typecheck && GOWORK=off go build -o "${TYPECHECK_BINARY}" . 2>&1)"
if [ 0 -ne $? ]; then
    printf 'typecheck	TYPECHECK_UNAVAILABLE	%s\n' "$(printf '%s' "${TYPECHECK_BUILD_OUTPUT}" | tr '\t\n' '  ')"
fi

for MODULE_PATH in "$@"; do
    [ -n "${MODULE_PATH}" ] || continue

    DECLARATION="$(cd "/app/${MODULE_PATH}" && GOWORK=off go mod edit -json 2>&1)"
    if [ 0 -ne $? ]; then
        printf '%s\tUNREADABLE\t%s\n' "${MODULE_PATH}" "$(printf '%s' "${DECLARATION}" | tr '\t\n' '  ')"
        continue
    fi

    DECLARED="$(printf '%s\n' "${DECLARATION}" | awk '
        function value(line) {
            sub(/^[^:]*:[ ]*/, "", line)
            gsub(/[",]/, "", line)
            return line
        }
        /^\t"Module": \{/  { section = "module"; next }
        /^\t"Require": \[/ { section = "require"; next }
        /^\t"Replace": \[/ { section = "replace"; next }
        /^\t"[A-Za-z]+":/  { section = "other"; entry = ""; next }
        section == "require" && /^\t\t\t"Path": /    { path = value($0); next }
        section == "require" && /^\t\t\t"Version": / { print "PIN\t" path "@" value($0); next }
        section == "replace" && /^\t\t\t"Old": \{/   { entry = "old"; next }
        section == "replace" && /^\t\t\t"New": \{/   { entry = "new"; next }
        section == "replace" && entry == "old" && /^\t\t\t\t"Path": / { print "REPLACE\t" value($0); next }
    ')"

    MELODY_REPLACE="$(printf '%s\n' "${DECLARED}" | awk -F'\t' '$1 == "REPLACE" && $2 ~ /^github\.com\/precision-soft\/melody/ { print $2 }' | tr '\n' ' ')"
    if [ -n "${MELODY_REPLACE}" ]; then
        printf '%s\tSKIPPED\ta replace directive answers %slocally, so no pinned version is left to ask about\n' "${MODULE_PATH}" "${MELODY_REPLACE}"
        continue
    fi

    MELODY_PIN_COUNT="$(printf '%s\n' "${DECLARED}" | awk -F'\t' '$1 == "PIN" && $2 ~ /^github\.com\/precision-soft\/melody/' | grep -c . || true)"
    if [ 0 -eq "${MELODY_PIN_COUNT}" ]; then
        printf '%s\tSKIPPED\tthe module declares no melody requirement, so it pins no framework version to build against\n' "${MODULE_PATH}"
        continue
    fi

    UNRELEASED_PIN="$(printf '%s\n' "${DECLARED}" | awk -F'\t' -v released="${MELODY_RELEASED_MODULE_PATH_LIST}" '
        BEGIN { count = split(released, list, "\n"); for (i = 1; i <= count; i++) { known[list[i]] = 1 } }
        $1 == "PIN" && $2 ~ /^github\.com\/precision-soft\/melody/ {
            path = $2
            sub(/@.*$/, "", path)
            if (!(path in known)) { printf "%s ", $2 }
        }
    ')"
    if [ -n "${UNRELEASED_PIN}" ]; then
        printf '%s\tSKIPPED\tit pins %swhose major no tag has released yet, so there is no published contract to build against\n' "${MODULE_PATH}" "${UNRELEASED_PIN}"
        continue
    fi

    printf '%s\n' "${DECLARED}" | awk -F'\t' '$1 == "PIN" && $2 ~ /^github\.com\/precision-soft\/melody/ { print $2 }' |
        while IFS= read -r PIN_LINE; do
            [ -n "${PIN_LINE}" ] || continue
            printf '%s\tPIN\t%s\n' "${MODULE_PATH}" "${PIN_LINE}"
        done

    OUTPUT="$(cd "/app/${MODULE_PATH}" && GOWORK=off go build -gcflags=all=-e ./... 2>&1)"
    EXIT_CODE=$?

    if [ 0 -eq "${EXIT_CODE}" ]; then
        printf '%s\tBUILT\n' "${MODULE_PATH}"
        continue
    fi

    printf '%s\n' "${OUTPUT}" | tr '\t' ' ' | awk -v module="${MODULE_PATH}" 'NF { print module "\tDIAGNOSTIC\t" $0 }' | tr -d '\r'

    PACKAGE_COUNT="$(cd "/app/${MODULE_PATH}" && GOWORK=off go list -e ./... 2>/dev/null | grep -c . || true)"
    printf '%s\tPACKAGES\t%s\n' "${MODULE_PATH}" "${PACKAGE_COUNT}"
    if [ -x "${TYPECHECK_BINARY}" ]; then
        (cd "/app/${MODULE_PATH}" && "${TYPECHECK_BINARY}" 2>&1) | tr '\t' ' ' | tr -d '\r' | awk -v module="${MODULE_PATH}" '
            /^CHECKED / { print module "\tCHECKED\t" substr($0, 9); next }
            NF { print module "\tDIAGNOSTIC\t" $0 }'
    fi
    printf '%s\tFAILED\t%s\n' "${MODULE_PATH}" "${EXIT_CODE}"
done
CONTAINER_SCRIPT
)"

UNREADABLE_LINE_LIST_STRING="$(printf '%s\n' "${BUILD_OUTPUT_STRING}" | grep $'\tUNREADABLE\t' || true)"
if [[ "" != "${UNREADABLE_LINE_LIST_STRING}" ]]; then
    printf '%s\n' "${UNREADABLE_LINE_LIST_STRING}" | cut -f1,3- | sed 's/^/    /'
    fail "the toolchain could not read the module declaration of the module(s) above — the band cannot tell what version they pin, and a module whose pin it cannot read is not a module that passed"
fi

TYPECHECK_UNAVAILABLE_LINE_STRING="$(printf '%s\n' "${BUILD_OUTPUT_STRING}" | grep $'\tTYPECHECK_UNAVAILABLE\t' || true)"
if [[ "" != "${TYPECHECK_UNAVAILABLE_LINE_STRING}" ]]; then
    printf '%s\n' "${TYPECHECK_UNAVAILABLE_LINE_STRING}" | cut -f3- | sed 's/^/    /'
    fail "the type checker under .dev/validate/typecheck did not build — without it a package that imports a failing package of its module is checked by nothing, and an ahead row would vouch for it unread"
fi

TERMINAL_LINE_COUNT_NUMBER="$(printf '%s\n' "${BUILD_OUTPUT_STRING}" | grep -cE $'\t(BUILT|SKIPPED|FAILED)(\t|$)' || true)"
if [[ "${TERMINAL_LINE_COUNT_NUMBER}" -ne "${#MODULE_RELATIVE_PATH_LIST[@]}" ]]; then
    fail "${TERMINAL_LINE_COUNT_NUMBER} of the ${#MODULE_RELATIVE_PATH_LIST[@]} modules run reported a result — a module that vanished from the run is not a module that built"
fi

BUILT_COUNT_NUMBER="$(printf '%s\n' "${BUILD_OUTPUT_STRING}" | grep -c $'\tBUILT$' || true)"
SKIPPED_LINE_LIST_STRING="$(printf '%s\n' "${BUILD_OUTPUT_STRING}" | grep $'\tSKIPPED\t' || true)"
SKIPPED_COUNT_NUMBER="$(printf '%s\n' "${SKIPPED_LINE_LIST_STRING}" | grep -c . || true)"
FAILED_MODULE_LIST_STRING="$(printf '%s\n' "${BUILD_OUTPUT_STRING}" | grep $'\tFAILED\t' | cut -f1 | sort -u || true)"

while IFS= read -r FAILED_MODULE_STRING; do
    if [[ "" = "${FAILED_MODULE_STRING}" ]]; then
        continue
    fi
    if ! printf '%s\n' "${BUILD_OUTPUT_STRING}" | grep -F "${FAILED_MODULE_STRING}"$'\tDIAGNOSTIC\t' | grep -E '\.go:[0-9]+:[0-9]+: ' >/dev/null; then
        printf '%s\n' "${BUILD_OUTPUT_STRING}" | grep -F "${FAILED_MODULE_STRING}"$'\tDIAGNOSTIC\t' | cut -f3- | sed 's/^/    /' || true
        fail "the build of ${FAILED_MODULE_STRING} failed with no compiler diagnostic in it — that is the toolchain or the network failing, not a compatibility finding; the band cannot answer its question and reporting success here would mean it silently contributed nothing"
    fi
done <<<"${FAILED_MODULE_LIST_STRING}"

MEASURED_FACT_LIST_STRING="$(
    printf '%s\n' "${BUILD_OUTPUT_STRING}" |
        { grep $'\tDIAGNOSTIC\t' || true; } |
        awk -F'\t' '
        function shorten(text,    result) {
            result = text
            gsub(/"/, "", result)
            sub(/^\*/, "", result)
            sub(/^github\.com\/precision-soft\/melody\//, "", result)
            sub(/^v[0-9]+\//, "", result)
            sub(/^github\.com\/precision-soft\/melody$/, "melody", result)
            return result
        }
        {
            module = $1
            message = $3
            if (message !~ /\.go:[0-9]+:[0-9]+: /) {
                next
            }
            sub(/^.*\.go:[0-9]+:[0-9]+: /, "", message)

            interface_name = ""
            if (match(message, /does not implement [^ ]+ \(/)) {
                interface_name = substr(message, RSTART + 19, RLENGTH - 21)
                interface_name = shorten(interface_name)
            }

            if (match(message, /wrong type for method [A-Za-z0-9_]+/)) {
                member = substr(message, RSTART + 22, RLENGTH - 22)
                print module "\tcontract\t" (interface_name == "" ? "" : interface_name ".") member
                next
            }
            if (match(message, /missing method [A-Za-z0-9_]+/)) {
                member = substr(message, RSTART + 15, RLENGTH - 15)
                print module "\tcontract\t" (interface_name == "" ? "" : interface_name ".") member
                next
            }
            if (message ~ /^undefined: /) {
                print module "\tahead\t" shorten(substr(message, 12))
                next
            }
            if (match(message, / undefined \(type .* has no field or method [A-Za-z0-9_]+\)/)) {
                detail = substr(message, RSTART, RLENGTH)
                type_start = index(detail, "(type ") + 6
                type_end = index(detail, " has no field or method ")
                owner = shorten(substr(detail, type_start, type_end - type_start))
                member = substr(detail, type_end + 24)
                sub(/\)$/, "", member)
                print module "\tahead\t" owner "." member
                next
            }
            gsub(/  +/, " ", message)
            print module "\tcontract\t" message
        }' |
        sort -u
)"

CLASSIFIED_MODULE_COUNT_NUMBER="$(printf '%s\n' "${MEASURED_FACT_LIST_STRING}" | awk -F'\t' 'NF >= 3 { print $1 }' | sort -u | grep -c . || true)"

get_module_class() {
    local MODULE_PATH_STRING="${1:?}"

    if grep -Fq "${MODULE_PATH_STRING}"$'\tcontract\t' <<<"${MEASURED_FACT_LIST_STRING}"; then
        printf 'contract'
        return 0
    fi

    printf 'ahead'
}

get_module_symbol_list() {
    local MODULE_PATH_STRING="${1:?}"

    printf '%s\n' "${MEASURED_FACT_LIST_STRING}" |
        awk -F'\t' -v module="${MODULE_PATH_STRING}" 'NF >= 3 && $1 == module { print $3 }' |
        sort -u |
        paste -sd',' - |
        sed 's/,/, /g'
}

get_module_pin_list() {
    local MODULE_PATH_STRING="${1:?}"

    printf '%s\n' "${BUILD_OUTPUT_STRING}" |
        awk -F'\t' -v module="${MODULE_PATH_STRING}" 'NF >= 3 && $1 == module && $2 == "PIN" { print $3 }' |
        sort -u |
        paste -sd',' - |
        sed 's/,/, /g'
}

if [[ "true" = "${REPORT_BOOLEAN}" ]]; then
    if [[ "" = "${FAILED_MODULE_LIST_STRING}" ]]; then
        info "every one of the ${BUILT_COUNT_NUMBER} built module(s) compiles against its declared pin — no baseline row is needed"
        exit 0
    fi
    while IFS= read -r FAILED_MODULE_STRING; do
        if [[ "" = "${FAILED_MODULE_STRING}" ]]; then
            continue
        fi
        printf '%s ~ %s ~ %s ~ \n' \
            "${FAILED_MODULE_STRING}" \
            "$(get_module_class "${FAILED_MODULE_STRING}")" \
            "$(get_module_symbol_list "${FAILED_MODULE_STRING}")"
    done <<<"${FAILED_MODULE_LIST_STRING}"
    exit 0
fi

FAILED_MODULE_COUNT_NUMBER="$(printf '%s\n' "${FAILED_MODULE_LIST_STRING}" | grep -c . || true)"

info "${#MODULE_RELATIVE_PATH_LIST[@]} of ${DISCOVERED_MODULE_COUNT_NUMBER} discovered integration module(s) run: ${BUILT_COUNT_NUMBER} built against their declared pin, ${SKIPPED_COUNT_NUMBER} skipped, ${FAILED_MODULE_COUNT_NUMBER} failed, ${#BASELINE_MODULE_LIST[@]} baseline row(s)"

while IFS= read -r SKIPPED_LINE_STRING; do
    if [[ "" = "${SKIPPED_LINE_STRING}" ]]; then
        continue
    fi
    info "skipped $(printf '%s' "${SKIPPED_LINE_STRING}" | cut -f1): $(printf '%s' "${SKIPPED_LINE_STRING}" | cut -f3-)"
done <<<"${SKIPPED_LINE_LIST_STRING}"

if [[ $((BUILT_COUNT_NUMBER + SKIPPED_COUNT_NUMBER + FAILED_MODULE_COUNT_NUMBER)) -ne "${#MODULE_RELATIVE_PATH_LIST[@]}" ]]; then
    fail "built ${BUILT_COUNT_NUMBER} + skipped ${SKIPPED_COUNT_NUMBER} + failed ${FAILED_MODULE_COUNT_NUMBER} does not equal the ${#MODULE_RELATIVE_PATH_LIST[@]} modules run — the run did not account for every module"
fi

if [[ "${CLASSIFIED_MODULE_COUNT_NUMBER}" -ne "${FAILED_MODULE_COUNT_NUMBER}" ]]; then
    fail "${CLASSIFIED_MODULE_COUNT_NUMBER} of the ${FAILED_MODULE_COUNT_NUMBER} failed module(s) produced a classified diagnostic — a failure the reader could not classify is not a failure it may ignore"
fi

FAILED_BOOLEAN="false"
CONTRACT_ROW_LIST_STRING=""
AHEAD_ROW_LIST_STRING=""

while IFS= read -r FAILED_MODULE_STRING; do
    if [[ "" = "${FAILED_MODULE_STRING}" ]]; then
        continue
    fi

    MEASURED_CLASS_STRING="$(get_module_class "${FAILED_MODULE_STRING}")"
    MEASURED_SYMBOL_STRING="$(get_module_symbol_list "${FAILED_MODULE_STRING}")"

    MODULE_PACKAGE_COUNT_NUMBER="$(awk -F'\t' -v module="${FAILED_MODULE_STRING}" '$1 == module && $2 == "PACKAGES" { print $3; exit }' <<<"${BUILD_OUTPUT_STRING}")"
    MODULE_CHECKED_COUNT_NUMBER="$(printf '%s\n' "${BUILD_OUTPUT_STRING}" | awk -F'\t' -v module="${FAILED_MODULE_STRING}" '$1 == module && $2 == "CHECKED"' | grep -c . || true)"
    if [[ "" = "${MODULE_PACKAGE_COUNT_NUMBER}" || "${MODULE_CHECKED_COUNT_NUMBER}" -ne "${MODULE_PACKAGE_COUNT_NUMBER}" ]]; then
        FAILED_BOOLEAN="true"
        println "unchecked: ${FAILED_MODULE_STRING} has ${MODULE_PACKAGE_COUNT_NUMBER:-?} package(s) and the type checker reached ${MODULE_CHECKED_COUNT_NUMBER} — the rest are vouched for by nothing"
        continue
    fi

    BASELINE_INDEX_NUMBER=-1
    for INDEX_NUMBER in "${!BASELINE_MODULE_LIST[@]}"; do
        if [[ "${BASELINE_MODULE_LIST[${INDEX_NUMBER}]}" = "${FAILED_MODULE_STRING}" ]]; then
            BASELINE_INDEX_NUMBER="${INDEX_NUMBER}"
            break
        fi
    done

    if [[ -1 -eq "${BASELINE_INDEX_NUMBER}" ]]; then
        FAILED_BOOLEAN="true"
        println "unfiled: ${FAILED_MODULE_STRING} does not build against its declared pin ($(get_module_pin_list "${FAILED_MODULE_STRING}")) — class ${MEASURED_CLASS_STRING}, ${MEASURED_SYMBOL_STRING}"
        continue
    fi

    if [[ "${BASELINE_CLASS_LIST[${BASELINE_INDEX_NUMBER}]}" != "${MEASURED_CLASS_STRING}" ]]; then
        FAILED_BOOLEAN="true"
        println "class changed: ${FAILED_MODULE_STRING} is filed as ${BASELINE_CLASS_LIST[${BASELINE_INDEX_NUMBER}]} and measures ${MEASURED_CLASS_STRING} — a routine pin lag that became a contract break is exactly what this band exists to surface, and the row has to be re-decided"
        continue
    fi

    if [[ "${BASELINE_SYMBOL_LIST[${BASELINE_INDEX_NUMBER}]}" != "${MEASURED_SYMBOL_STRING}" ]]; then
        FAILED_BOOLEAN="true"
        println "symbols changed: ${FAILED_MODULE_STRING} is filed for '${BASELINE_SYMBOL_LIST[${BASELINE_INDEX_NUMBER}]}' and measures '${MEASURED_SYMBOL_STRING}' — the row describes a different failure than the one that occurs, so it has to be rewritten"
        continue
    fi

    if [[ "contract" = "${MEASURED_CLASS_STRING}" ]]; then
        CONTRACT_ROW_LIST_STRING="${CONTRACT_ROW_LIST_STRING}${FAILED_MODULE_STRING} ($(get_module_pin_list "${FAILED_MODULE_STRING}"), ${MODULE_CHECKED_COUNT_NUMBER}/${MODULE_PACKAGE_COUNT_NUMBER} packages type-checked): ${MEASURED_SYMBOL_STRING}"$'\n'
    else
        AHEAD_ROW_LIST_STRING="${AHEAD_ROW_LIST_STRING}${FAILED_MODULE_STRING} ($(get_module_pin_list "${FAILED_MODULE_STRING}"), ${MODULE_CHECKED_COUNT_NUMBER}/${MODULE_PACKAGE_COUNT_NUMBER} packages type-checked): ${MEASURED_SYMBOL_STRING}"$'\n'
    fi
done <<<"${FAILED_MODULE_LIST_STRING}"

for INDEX_NUMBER in "${!BASELINE_MODULE_LIST[@]}"; do
    if grep -Fxq "${BASELINE_MODULE_LIST[${INDEX_NUMBER}]}" <<<"${FAILED_MODULE_LIST_STRING}"; then
        continue
    fi

    if ! grep -Fxq -- "${BASELINE_MODULE_LIST[${INDEX_NUMBER}]}" <<<"${DISCOVERED_MODULE_LIST_STRING}"; then
        FAILED_BOOLEAN="true"
        println "stale baseline row: ${BASELINE_MODULE_LIST[${INDEX_NUMBER}]} is no longer an integration module in this tree — the row names something the run cannot measure, so it has to go"
        continue
    fi

    if ! grep -Fxq -- "${BASELINE_MODULE_LIST[${INDEX_NUMBER}]}" <<<"${SELECTED_MODULE_LIST_STRING}"; then
        continue
    fi

    FAILED_BOOLEAN="true"
    println "stale baseline row: ${BASELINE_MODULE_LIST[${INDEX_NUMBER}]} now builds against its declared pin — the row has to go"
done

if [[ "true" = "${FAILED_BOOLEAN}" ]]; then
    fail "the modules that do not build against their declared pin and the baseline disagree — repair the break or file it with its class and a reason, and delete every stale row"
fi

if [[ "" != "${CONTRACT_ROW_LIST_STRING}" ]]; then
    println ""
    println "NON-BACKWARDS-COMPATIBLE SURFACE — the pinned version has these names and the integration no longer satisfies them."
    println "Raising the pin does not answer this: a third party implementing the same interface stops compiling too."
    while IFS= read -r CONTRACT_ROW_STRING; do
        if [[ "" = "${CONTRACT_ROW_STRING}" ]]; then
            continue
        fi
        println "    ${CONTRACT_ROW_STRING}"
    done <<<"${CONTRACT_ROW_LIST_STRING}"
    println ""
fi

if [[ "" != "${AHEAD_ROW_LIST_STRING}" ]]; then
    println "source ahead of the pinned tag — the expected state of an unreleased branch. The release train"
    println "raises these pins, the modules build, and this band then DEMANDS the rows be deleted."
    while IFS= read -r AHEAD_ROW_STRING; do
        if [[ "" = "${AHEAD_ROW_STRING}" ]]; then
            continue
        fi
        println "    ${AHEAD_ROW_STRING}"
    done <<<"${AHEAD_ROW_LIST_STRING}"
fi

success "every integration module either builds against the version its go.mod pins or is filed with its class and a reason, every package of a filed module type-checked past its failing ones, and every baseline row still occurs"
