#!/usr/bin/env bash

# Runs govulncheck over every Go module in the tree and gates on the REACHABLE findings.
#
#   .dev/validate/vulncheck.sh [--report]
#   .dev/validate/vulncheck.sh --module DIR [--module DIR ...]
#   .dev/validate/vulncheck.sh --list
#
# The band exists because no other lane asks the question at all: vet, the tests and the race detector
# judge the code this repository writes, and the parity and citation bands judge what it documents — none
# of them reads a security advisory. A vulnerable function this code actually calls is green everywhere
# else by construction.
#
# The gate is on reachability, which is the analysis govulncheck exists to do: an advisory against a
# module this tree merely requires, in code no call path here reaches, is reported by the tool as
# informational and deliberately not gated — the dependency pinning policy of the integration modules
# pins the OLDEST version that compiles, so ungated informational findings are expected and bumping every
# pin they name would defeat that policy for nothing the binary can execute.
#
# Findings that ARE reachable land in `vulncheck.baseline`, one line per module and advisory, with a
# mandatory reason. The baseline is bidirectional, like the citation band's: a reachable finding with no
# line fails the check, and a line whose finding no longer occurs fails it just as loudly — the advisory
# it excuses is gone, so the line has to go. That second half is what makes a toolchain bump visible: the
# standard-library class dies wholesale at the next image rebuild, and this band then demands the rows be
# deleted rather than letting them rot into a suppression list.
#
# Unlike its neighbours this band needs the development container: the Go toolchain lives there, and the
# scan runs against the toolchain that builds — which is also why a standard-library advisory is a row
# here until the IMAGE moves, not until any go.mod does. govulncheck is installed into the container on
# first use, at the version pinned below, and needs the network for the module download and for the
# vulnerability database.
#
# `--report` prints the current reachable findings as baseline-shaped rows (reason left for the reader to
# write at the site), for regenerating the baseline after a toolchain or dependency move.
#
# `--module DIR` scans only the named modules, each one a module the band discovers, and compares only the
# baseline rows of those modules; a row naming no discovered module is still stale. `--list` prints the
# discovered modules and needs no container: all.sh reads it to key the band per module.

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
BASELINE_FILE_PATH="${REPOSITORY_ROOT_DIRECTORY_STRING}/.dev/validate/vulncheck.baseline"

# the tool is pinned, not `@latest`: the container builds it with the image's own toolchain under
# GOTOOLCHAIN=local, so the day the tool's `go` directive moves past the image the install is refused and
# the whole gate is red on a release nobody here made. The database the scan reads is fetched live
# whatever the tool version, so the pin costs nothing an advisory could name. It moves together with the
# FROM line of `.dev/docker/Dockerfile`: v1.8.0 requires go 1.26, which the golang:1.26 image satisfies.
GOVULNCHECK_VERSION_STRING="v1.8.0"

# the same module set the --all lane of all.sh validates, from the same discovery: the root module, the
# versioned majors, every example application, every integration module, and the e2e harness. Each one scans
# with GOWORK=off, against the versions its own go.mod pins, except the modules the compatibility baseline files.
get_scanned_module_relative_path_list() {
    {
        if [[ -f "${REPOSITORY_ROOT_DIRECTORY_STRING}/go.mod" ]]; then
            printf '.\n'
        fi
        if [[ -f "${REPOSITORY_ROOT_DIRECTORY_STRING}/.example/go.mod" ]]; then
            printf '.example\n'
        fi

        local VERSIONED_DIR_STRING
        for VERSIONED_DIR_STRING in "${REPOSITORY_ROOT_DIRECTORY_STRING}"/v[0-9]*/; do
            VERSIONED_DIR_STRING="${VERSIONED_DIR_STRING%/}"
            if [[ -f "${VERSIONED_DIR_STRING}/go.mod" ]]; then
                printf '%s\n' "${VERSIONED_DIR_STRING#${REPOSITORY_ROOT_DIRECTORY_STRING}/}"
            fi
            if [[ -f "${VERSIONED_DIR_STRING}/.example/go.mod" ]]; then
                printf '%s\n' "${VERSIONED_DIR_STRING#${REPOSITORY_ROOT_DIRECTORY_STRING}/}/.example"
            fi
        done

        local INTEGRATION_ROOT_STRING
        for INTEGRATION_ROOT_STRING in "${REPOSITORY_ROOT_DIRECTORY_STRING}/integrations" "${REPOSITORY_ROOT_DIRECTORY_STRING}"/v[0-9]*/integrations; do
            if [[ -d "${INTEGRATION_ROOT_STRING}" ]]; then
                find "${INTEGRATION_ROOT_STRING}" -maxdepth 5 -name go.mod -print 2>/dev/null |
                    while IFS= read -r GO_MOD_PATH_STRING; do
                        if [[ "" = "${GO_MOD_PATH_STRING}" ]]; then
                            continue
                        fi
                        local MODULE_DIR_STRING
                        MODULE_DIR_STRING="$(dirname "${GO_MOD_PATH_STRING}")"
                        printf '%s\n' "${MODULE_DIR_STRING#${REPOSITORY_ROOT_DIRECTORY_STRING}/}"
                    done
            fi
        done

        local HARNESS_MODULE_STRING
        for HARNESS_MODULE_STRING in .dev/e2e .dev/e2e/v4lib; do
            if [[ -f "${REPOSITORY_ROOT_DIRECTORY_STRING}/${HARNESS_MODULE_STRING}/go.mod" ]]; then
                printf '%s\n' "${HARNESS_MODULE_STRING}"
            fi
        done
    } | sort -u
}

DISCOVERED_MODULE_LIST_STRING="$(get_scanned_module_relative_path_list)"

if [[ "" = "${DISCOVERED_MODULE_LIST_STRING}" ]]; then
    fail "no Go module found to scan — an empty module list here would report a pass over nothing"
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


# the modules the compatibility baseline files as not building against the framework version their own go.mod
# pins: they cannot load with the workspace off, so they alone scan through go.work, and the run names them
WORKSPACE_MODULE_LIST_STRING="$(grep -v '^#' "${REPOSITORY_ROOT_DIRECTORY_STRING}/.dev/validate/compatibility.baseline" 2>/dev/null | grep -v '^[[:space:]]*$' | awk -F' ~ ' '{ print $1 }' | tr '\n' ' ' || true)"

# the modules that pin a melody major no tag has released yet cannot load with the workspace off either, since the
# proxy serves no version of a major under construction: they scan through go.work as well, and the run names them
RELEASED_MODULE_PATH_LIST_STRING="$(released_melody_module_path_list "${REPOSITORY_ROOT_DIRECTORY_STRING}")"
if [[ "" = "${RELEASED_MODULE_PATH_LIST_STRING}" ]]; then
    fail "no released melody major was read from the tags — without them every module would scan through the workspace"
fi
for MODULE_RELATIVE_PATH_STRING in "${MODULE_RELATIVE_PATH_LIST[@]}"; do
    if [[ -n "$(unreleased_melody_requirement_list "${REPOSITORY_ROOT_DIRECTORY_STRING}/${MODULE_RELATIVE_PATH_STRING}/go.mod" "${RELEASED_MODULE_PATH_LIST_STRING}")" ]]; then
        WORKSPACE_MODULE_LIST_STRING="${WORKSPACE_MODULE_LIST_STRING}${MODULE_RELATIVE_PATH_STRING} "
    fi
done

# one container invocation for the whole scan: the loop runs inside, and every line of the protocol names
# the module it is about, so a module that produced no line at all is detected on the host rather than
# silently counted as clean. govulncheck answers 0 for a clean module and 3 for one with findings; any
# other exit is the tool failing, which is a failure of the band, never a pass.
SCAN_OUTPUT_STRING="$(
    docker_compose_no_log exec -T "${SERVICE_NAME_STRING}" sh -s -- "${GOVULNCHECK_VERSION_STRING}" "${WORKSPACE_MODULE_LIST_STRING}" "${MODULE_RELATIVE_PATH_LIST[@]}" <<'CONTAINER_SCRIPT'
set -u
GOVULNCHECK_VERSION="$1"
WORKSPACE_MODULE_LIST="$2"
shift 2
# an install that fails hands its last lines to the host under the same DETAIL shape a failing module
# uses, so the refusal names the cause instead of only the fact
if ! command -v govulncheck >/dev/null 2>&1; then
    INSTALL_OUTPUT="$(go install "golang.org/x/vuln/cmd/govulncheck@${GOVULNCHECK_VERSION}" 2>&1)"
    INSTALL_EXIT_CODE=$?
    if [ 0 -ne "${INSTALL_EXIT_CODE}" ] || ! command -v govulncheck >/dev/null 2>&1; then
        printf 'PROTOCOL\tINSTALL-FAILED\n'
        printf '%s\n' "${INSTALL_OUTPUT}" | tail -5 | awk '{ print "PROTOCOL\tDETAIL\t" $0 }' | tr -d '\r'
        exit 0
    fi
fi
for MODULE_PATH in "$@"; do
    [ -n "${MODULE_PATH}" ] || continue
    # a module scans against the versions its own go.mod pins, with the workspace off: that is what a user who
    # requires it resolves, and go.work would let a sibling's higher requirement hide a vulnerable pin. A module
    # the compatibility baseline files as not building against its own pin cannot load that way; it scans through
    # the workspace and says so on its own line.
    case " ${WORKSPACE_MODULE_LIST} " in
        *" ${MODULE_PATH} "*)
            OUTPUT="$(cd "/app/${MODULE_PATH}" && govulncheck ./... 2>&1)"
            EXIT_CODE=$?
            printf '%s\tWORKSPACE\n' "${MODULE_PATH}"
            ;;
        *)
            OUTPUT="$(cd "/app/${MODULE_PATH}" && GOWORK=off govulncheck ./... 2>&1)"
            EXIT_CODE=$?
            ;;
    esac
    if [ 0 -ne "${EXIT_CODE}" ] && [ 3 -ne "${EXIT_CODE}" ]; then
        printf '%s\tERROR\t%s\n' "${MODULE_PATH}" "${EXIT_CODE}"
        printf '%s\n' "${OUTPUT}" | tail -5 | awk -v module="${MODULE_PATH}" '{ print module "\tDETAIL\t" $0 }' | tr -d '\r'
        continue
    fi
    printf '%s\n' "${OUTPUT}" | grep -oE 'GO-[0-9]{4}-[0-9]+' | sort -u | while IFS= read -r FINDING_ID; do
        printf '%s\tFINDING\t%s\n' "${MODULE_PATH}" "${FINDING_ID}"
    done
    printf '%s\tSCANNED\n' "${MODULE_PATH}"
done
CONTAINER_SCRIPT
)"

if grep -Fxq $'PROTOCOL\tINSTALL-FAILED' <<<"${SCAN_OUTPUT_STRING}"; then
    printf '%s\n' "${SCAN_OUTPUT_STRING}" | grep $'^PROTOCOL\tDETAIL\t' | cut -f3- || true
    fail "govulncheck is not installed in the ${SERVICE_NAME_STRING} container and installing golang.org/x/vuln/cmd/govulncheck@${GOVULNCHECK_VERSION_STRING} failed (the tool's last lines are above) — the band cannot run, and reporting success here would mean it silently contributed nothing"
fi

SCANNED_COUNT_NUMBER="$(printf '%s\n' "${SCAN_OUTPUT_STRING}" | grep -c $'\tSCANNED$' || true)"
WORKSPACE_SCANNED_LIST_STRING="$(printf '%s\n' "${SCAN_OUTPUT_STRING}" | grep $'\tWORKSPACE$' | cut -f1 | tr '\n' ' ' || true)"
if [[ "" != "${WORKSPACE_SCANNED_LIST_STRING}" ]]; then
    info "scanned through go.work, since the compatibility baseline files them as not building against their own pin or they pin a melody major no tag has released yet: ${WORKSPACE_SCANNED_LIST_STRING}"
fi
ERROR_LINE_LIST_STRING="$(printf '%s\n' "${SCAN_OUTPUT_STRING}" | grep $'\tERROR\t' || true)"
FINDING_LINE_LIST_STRING="$(printf '%s\n' "${SCAN_OUTPUT_STRING}" | grep $'\tFINDING\t' || true)"

if [[ "" != "${ERROR_LINE_LIST_STRING}" ]]; then
    printf '%s\n' "${SCAN_OUTPUT_STRING}" | grep $'\tDETAIL\t' || true
    fail "govulncheck failed on: $(printf '%s\n' "${ERROR_LINE_LIST_STRING}" | cut -f1 | sort -u | tr '\n' ' ')"
fi

if [[ "${SCANNED_COUNT_NUMBER}" -ne "${#MODULE_RELATIVE_PATH_LIST[@]}" ]]; then
    fail "scanned ${SCANNED_COUNT_NUMBER} of ${#MODULE_RELATIVE_PATH_LIST[@]} modules — a module that vanished from the scan is not a clean module"
fi

if [[ "true" = "${REPORT_BOOLEAN}" ]]; then
    if [[ "" = "${FINDING_LINE_LIST_STRING}" ]]; then
        info "no reachable finding in any of the ${SCANNED_COUNT_NUMBER} modules"
        exit 0
    fi
    printf '%s\n' "${FINDING_LINE_LIST_STRING}" | while IFS=$'\t' read -r MODULE_PATH_STRING _ FINDING_ID_STRING; do
        printf '%s ~ %s ~ \n' "${MODULE_PATH_STRING}" "${FINDING_ID_STRING}"
    done
    exit 0
fi

# the baseline rows: module ~ advisory ~ reason, reason mandatory, no wildcards
BASELINE_KEY_LIST=()
if [[ -f "${BASELINE_FILE_PATH}" ]]; then
    while IFS= read -r BASELINE_LINE_STRING; do
        case "${BASELINE_LINE_STRING}" in
            ''|'#'*) continue ;;
        esac
        BASELINE_MODULE_STRING="$(printf '%s' "${BASELINE_LINE_STRING}" | cut -d'~' -f1 | sed 's/^ *//; s/ *$//')"
        BASELINE_FINDING_STRING="$(printf '%s' "${BASELINE_LINE_STRING}" | cut -d'~' -f2 | sed 's/^ *//; s/ *$//')"
        BASELINE_REASON_STRING="$(printf '%s' "${BASELINE_LINE_STRING}" | cut -d'~' -f3- | sed 's/^ *//; s/ *$//')"
        if [[ "" = "${BASELINE_MODULE_STRING}" || "" = "${BASELINE_FINDING_STRING}" || "" = "${BASELINE_REASON_STRING}" ]]; then
            fail "malformed baseline line (module ~ advisory ~ reason, all mandatory): ${BASELINE_LINE_STRING}"
        fi
        case "${BASELINE_MODULE_STRING}${BASELINE_FINDING_STRING}" in
            *'*'*) fail "wildcard refused in baseline line: ${BASELINE_LINE_STRING}" ;;
        esac
        # a row of a discovered module this run does not scan is neither new nor stale here; a row naming no
        # discovered module is compared whatever was asked, so it fails as stale on every run
        if grep -Fxq -- "${BASELINE_MODULE_STRING}" <<<"${DISCOVERED_MODULE_LIST_STRING}" && ! grep -Fxq -- "${BASELINE_MODULE_STRING}" <<<"${SELECTED_MODULE_LIST_STRING}"; then
            continue
        fi
        BASELINE_KEY_LIST+=("${BASELINE_MODULE_STRING}"$'\t'"${BASELINE_FINDING_STRING}")
    done < "${BASELINE_FILE_PATH}"
fi

FOUND_KEY_LIST_STRING="$(printf '%s\n' "${FINDING_LINE_LIST_STRING}" | awk -F'\t' 'NF >= 3 { print $1 "\t" $3 }' | sort -u)"

NEW_FINDING_LIST_STRING=""
while IFS= read -r FOUND_KEY_STRING; do
    if [[ "" = "${FOUND_KEY_STRING}" ]]; then
        continue
    fi
    FOUND_IN_BASELINE_BOOLEAN="false"
    for BASELINE_KEY_STRING in ${BASELINE_KEY_LIST[@]+"${BASELINE_KEY_LIST[@]}"}; do
        if [[ "${FOUND_KEY_STRING}" = "${BASELINE_KEY_STRING}" ]]; then
            FOUND_IN_BASELINE_BOOLEAN="true"
            break
        fi
    done
    if [[ "false" = "${FOUND_IN_BASELINE_BOOLEAN}" ]]; then
        NEW_FINDING_LIST_STRING="${NEW_FINDING_LIST_STRING}${FOUND_KEY_STRING}"$'\n'
    fi
done <<<"${FOUND_KEY_LIST_STRING}"

STALE_ROW_LIST_STRING=""
for BASELINE_KEY_STRING in ${BASELINE_KEY_LIST[@]+"${BASELINE_KEY_LIST[@]}"}; do
    if ! grep -Fxq "${BASELINE_KEY_STRING}" <<<"${FOUND_KEY_LIST_STRING}"; then
        STALE_ROW_LIST_STRING="${STALE_ROW_LIST_STRING}${BASELINE_KEY_STRING}"$'\n'
    fi
done

FOUND_COUNT_NUMBER=0
if [[ "" != "${FOUND_KEY_LIST_STRING}" ]]; then
    FOUND_COUNT_NUMBER="$(printf '%s\n' "${FOUND_KEY_LIST_STRING}" | grep -c . || true)"
fi

info "${SCANNED_COUNT_NUMBER} of $(grep -c . <<<"${DISCOVERED_MODULE_LIST_STRING}") discovered module(s) scanned: ${FOUND_COUNT_NUMBER} reachable finding(s), ${#BASELINE_KEY_LIST[@]} baseline row(s)"

FAILED_BOOLEAN="false"

if [[ "" != "${NEW_FINDING_LIST_STRING}" ]]; then
    FAILED_BOOLEAN="true"
    while IFS=$'\t' read -r MODULE_PATH_STRING FINDING_ID_STRING; do
        if [[ "" = "${MODULE_PATH_STRING}" ]]; then
            continue
        fi
        println "new reachable finding: ${FINDING_ID_STRING} in ${MODULE_PATH_STRING} (https://pkg.go.dev/vuln/${FINDING_ID_STRING})"
    done <<<"${NEW_FINDING_LIST_STRING}"
fi

if [[ "" != "${STALE_ROW_LIST_STRING}" ]]; then
    FAILED_BOOLEAN="true"
    while IFS=$'\t' read -r MODULE_PATH_STRING FINDING_ID_STRING; do
        if [[ "" = "${MODULE_PATH_STRING}" ]]; then
            continue
        fi
        println "stale baseline row: ${FINDING_ID_STRING} in ${MODULE_PATH_STRING} no longer occurs — the row has to go"
    done <<<"${STALE_ROW_LIST_STRING}"
fi

if [[ "true" = "${FAILED_BOOLEAN}" ]]; then
    fail "the reachable findings and the baseline disagree — repair the finding or file it with a reason, and delete every stale row"
fi

success "every reachable finding is filed in the baseline with a reason, and every baseline row still occurs"
