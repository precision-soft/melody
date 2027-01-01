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

MODE_STRING="gate"
COMPARE_OLD_STRING=""
COMPARE_NEW_STRING=""
COMPARE_INTERFACES_FILE_STRING=""
REQUESTED_MODULE_LIST_STRING=""
if [[ "--report" = "${1-}" ]]; then
    MODE_STRING="report"
    if [[ "" != "${2-}" ]]; then
        fail "--report takes no argument"
    fi
elif [[ "--list" = "${1-}" ]]; then
    MODE_STRING="list"
    if [[ "" != "${2-}" ]]; then
        fail "--list takes no argument"
    fi
elif [[ "--module" = "${1-}" ]]; then
    while [[ 0 -lt $# ]]; do
        if [[ "--module" != "${1}" ]]; then
            fail "--module goes only with further --module: ${1}"
        fi
        if [[ "" = "${2-}" ]]; then
            fail "--module takes a module directory relative to the repository root"
        fi
        REQUESTED_MODULE_LIST_STRING="${REQUESTED_MODULE_LIST_STRING}${2}"$'\n'
        shift 2
    done
elif [[ "--compare" = "${1-}" ]]; then
    MODE_STRING="compare"
    COMPARE_OLD_STRING="${2-}"
    COMPARE_NEW_STRING="${3-}"
    if [[ "" = "${COMPARE_OLD_STRING}" || "" = "${COMPARE_NEW_STRING}" ]]; then
        fail "--compare needs OLD and NEW, each a module directory in this tree or a path@version"
    fi
    if [[ "--interfaces" = "${4-}" ]]; then
        COMPARE_INTERFACES_FILE_STRING="${5-}"
        if [[ "" = "${COMPARE_INTERFACES_FILE_STRING}" ]]; then
            fail "--interfaces takes the path of a contract list shaped like v4/.documentation/CONTRACT.md"
        fi
        if [[ "" != "${6-}" ]]; then
            fail "--compare takes OLD, NEW and an optional --interfaces FILE, nothing more"
        fi
    elif [[ "" != "${4-}" ]]; then
        fail "--compare takes OLD, NEW and an optional --interfaces FILE, nothing more"
    fi
elif [[ "" != "${1-}" ]]; then
    fail "unknown flag: ${1}"
fi

SERVICE_NAME_STRING="dev"
CONTAINER_ROOT_PATH="/app"
BASELINE_FILE_PATH="${REPOSITORY_ROOT_DIRECTORY_STRING}/.dev/validate/apidiff.baseline"
CONTRACT_FILE_RELATIVE_PATH="v4/.documentation/CONTRACT.md"
CONTRACT_FILE_PATH="${REPOSITORY_ROOT_DIRECTORY_STRING}/${CONTRACT_FILE_RELATIVE_PATH}"
CONTRACT_INTERFACE_OUTPUT_STRING=""
INTERFACE_LIST_GOWORK_STRING=""

APIDIFF_VERSION_STRING="v0.0.0-20260908205506-85c1c2202aba"

BASELINE_KEY_LIST=()
BASELINE_MODULE_LIST=()
BASELINE_CLASS_LIST=()
BASELINE_CHANGE_LIST=()
BASELINE_DISPOSITION_LIST=()
if [[ "gate" = "${MODE_STRING}" && -f "${BASELINE_FILE_PATH}" ]]; then
    while IFS= read -r BASELINE_LINE_STRING; do
        case "${BASELINE_LINE_STRING}" in
            ''|'#'*) continue ;;
        esac
        BASELINE_MODULE_STRING="$(printf '%s' "${BASELINE_LINE_STRING}" | cut -d'~' -f1 | sed 's/^ *//; s/ *$//')"
        BASELINE_CLASS_STRING="$(printf '%s' "${BASELINE_LINE_STRING}" | cut -d'~' -f2 | sed 's/^ *//; s/ *$//')"
        BASELINE_OBJECT_STRING="$(printf '%s' "${BASELINE_LINE_STRING}" | cut -d'~' -f3 | sed 's/^ *//; s/ *$//')"
        BASELINE_CHANGE_STRING="$(printf '%s' "${BASELINE_LINE_STRING}" | cut -d'~' -f4 | sed 's/^ *//; s/ *$//')"
        BASELINE_DISPOSITION_STRING="$(printf '%s' "${BASELINE_LINE_STRING}" | cut -d'~' -f5 | sed 's/^ *//; s/ *$//')"
        BASELINE_REASON_STRING="$(printf '%s' "${BASELINE_LINE_STRING}" | cut -d'~' -f6- | sed 's/^ *//; s/ *$//')"
        FIELD_COUNT_NUMBER="$(printf '%s' "${BASELINE_LINE_STRING}" | awk -F'~' '{ print NF }')"
        if [[ "${FIELD_COUNT_NUMBER}" -lt 6 ]]; then
            fail "malformed baseline line (module ~ class ~ object ~ change ~ disposition ~ reason, six fields): ${BASELINE_LINE_STRING}"
        fi
        if [[ "" = "${BASELINE_MODULE_STRING}" || "" = "${BASELINE_CLASS_STRING}" || "" = "${BASELINE_OBJECT_STRING}" || "" = "${BASELINE_CHANGE_STRING}" || "" = "${BASELINE_DISPOSITION_STRING}" ]]; then
            fail "malformed baseline line (module, class, object, change and disposition are mandatory): ${BASELINE_LINE_STRING}"
        fi
        if [[ "incompatible" != "${BASELINE_CLASS_STRING}" && "compatible" != "${BASELINE_CLASS_STRING}" ]]; then
            fail "unknown class '${BASELINE_CLASS_STRING}' in baseline line (expected incompatible or compatible): ${BASELINE_LINE_STRING}"
        fi
        if [[ "unclassified" != "${BASELINE_DISPOSITION_STRING}" && "keep" != "${BASELINE_DISPOSITION_STRING}" && "cut" != "${BASELINE_DISPOSITION_STRING}" ]]; then
            fail "unknown disposition '${BASELINE_DISPOSITION_STRING}' in baseline line (expected unclassified, keep or cut): ${BASELINE_LINE_STRING}"
        fi
        if [[ "unclassified" != "${BASELINE_DISPOSITION_STRING}" && "" = "${BASELINE_REASON_STRING}" ]]; then
            fail "a decided row has to say why — '${BASELINE_DISPOSITION_STRING}' with an empty reason is a decision nobody can review: ${BASELINE_LINE_STRING}"
        fi
        case "${BASELINE_MODULE_STRING}" in
            *'*'*|*'?'*) fail "wildcard refused in baseline line: ${BASELINE_LINE_STRING}" ;;
        esac
        BASELINE_KEY_STRING="${BASELINE_MODULE_STRING}"$'\t'"${BASELINE_OBJECT_STRING}"
        for EXISTING_INDEX_NUMBER in "${!BASELINE_KEY_LIST[@]}"; do
            if [[ "${BASELINE_KEY_LIST[${EXISTING_INDEX_NUMBER}]}" = "${BASELINE_KEY_STRING}" ]]; then
                fail "duplicate baseline row for ${BASELINE_OBJECT_STRING} in ${BASELINE_MODULE_STRING} — one object has one change and one decision, and a second row would be read by nothing: ${BASELINE_LINE_STRING}"
            fi
        done
        BASELINE_KEY_LIST+=("${BASELINE_KEY_STRING}")
        BASELINE_MODULE_LIST+=("${BASELINE_MODULE_STRING}")
        BASELINE_CLASS_LIST+=("${BASELINE_CLASS_STRING}")
        BASELINE_CHANGE_LIST+=("${BASELINE_CHANGE_STRING}")
        BASELINE_DISPOSITION_LIST+=("${BASELINE_DISPOSITION_STRING}")
    done < "${BASELINE_FILE_PATH}"
fi

get_published_module_relative_path_list() {
    {
        if [[ -f "${REPOSITORY_ROOT_DIRECTORY_STRING}/go.mod" ]]; then
            printf '.\n'
        fi

        local VERSIONED_DIRECTORY_STRING
        for VERSIONED_DIRECTORY_STRING in "${REPOSITORY_ROOT_DIRECTORY_STRING}"/v[0-9]*/; do
            VERSIONED_DIRECTORY_STRING="${VERSIONED_DIRECTORY_STRING%/}"
            if [[ -f "${VERSIONED_DIRECTORY_STRING}/go.mod" ]]; then
                printf '%s\n' "${VERSIONED_DIRECTORY_STRING#${REPOSITORY_ROOT_DIRECTORY_STRING}/}"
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
                        case "${GO_MOD_PATH_STRING}" in
                            */.example/*) continue ;;
                        esac
                        local MODULE_DIRECTORY_STRING
                        MODULE_DIRECTORY_STRING="$(dirname "${GO_MOD_PATH_STRING}")"
                        printf '%s\n' "${MODULE_DIRECTORY_STRING#${REPOSITORY_ROOT_DIRECTORY_STRING}/}"
                    done
            fi
        done
    } | sort -u
}

DISCOVERED_MODULE_LIST_STRING="$(get_published_module_relative_path_list)"

if [[ "list" = "${MODE_STRING}" ]]; then
    printf '%s\n' "${DISCOVERED_MODULE_LIST_STRING}"
    exit 0
fi

SELECTED_MODULE_LIST_STRING="${DISCOVERED_MODULE_LIST_STRING}"
if [[ "" != "${REQUESTED_MODULE_LIST_STRING}" ]]; then
    SELECTED_MODULE_LIST_STRING="$(select_requested_module_list "${REQUESTED_MODULE_LIST_STRING}" <<<"${DISCOVERED_MODULE_LIST_STRING}")"
fi

acquire_validation_lock

require_docker
require_docker_daemon

if ! docker_compose_service_exists "${SERVICE_NAME_STRING}"; then
    fail "missing docker compose service: ${SERVICE_NAME_STRING}"
fi

ensure_service_running "${SERVICE_NAME_STRING}"

read_module_path_list() {
    docker_compose_no_log exec -T "${SERVICE_NAME_STRING}" sh -s -- "$@" <<'CONTAINER_SCRIPT'
set -u
for MODULE_PATH in "$@"; do
    [ -n "${MODULE_PATH}" ] || continue
    DECLARATION="$(cd "/app/${MODULE_PATH}" && GOWORK=off go mod edit -json 2>&1)"
    if [ 0 -ne $? ]; then
        printf '%s\tUNREADABLE\t%s\n' "${MODULE_PATH}" "$(printf '%s' "${DECLARATION}" | tr '\t\n' '  ')"
        continue
    fi
    printf '%s\tMODULE\t%s\n' "${MODULE_PATH}" "$(printf '%s\n' "${DECLARATION}" | awk '
        /^\t"Module": \{/ { section = "module"; next }
        /^\t"[A-Za-z]+":/ { section = "other"; next }
        section == "module" && /^\t\t"Path": / { line = $0; sub(/^[^:]*:[ ]*/, "", line); gsub(/[",]/, "", line); print line; exit }
    ')"
done
CONTAINER_SCRIPT
}

get_latest_tag() {
    local MODULE_PATH_STRING="${1:?}"

    local SUB_PATH_STRING="${MODULE_PATH_STRING#github.com/precision-soft/melody}"
    SUB_PATH_STRING="${SUB_PATH_STRING#/}"
    local MAJOR_NUMBER=1
    if [[ "${SUB_PATH_STRING}" =~ (^|/)v([0-9]+)$ ]]; then
        MAJOR_NUMBER="${BASH_REMATCH[2]}"
        SUB_PATH_STRING="${SUB_PATH_STRING%v${MAJOR_NUMBER}}"
        SUB_PATH_STRING="${SUB_PATH_STRING%/}"
    fi
    local PREFIX_STRING=""
    if [[ "" != "${SUB_PATH_STRING}" ]]; then
        PREFIX_STRING="${SUB_PATH_STRING}/"
    fi

    git tag -l "${PREFIX_STRING}v${MAJOR_NUMBER}.*" \
        | sed -E 's/^(.*v[0-9]+\.[0-9]+\.[0-9]+)-/\1~/' \
        | sort -V \
        | sed -E 's/^(.*v[0-9]+\.[0-9]+\.[0-9]+)~/\1-/' \
        | awk 'END { if (NR) print }'
}

run_comparisons() {
    docker_compose_no_log exec -T "${SERVICE_NAME_STRING}" sh -s -- "${APIDIFF_VERSION_STRING}" "$@" <<'CONTAINER_SCRIPT'
set -u
APIDIFF_VERSION="$1"
shift
if ! command -v apidiff >/dev/null 2>&1; then
    INSTALL_OUTPUT="$(go install "golang.org/x/exp/cmd/apidiff@${APIDIFF_VERSION}" 2>&1)"
    INSTALL_EXIT_CODE=$?
    if [ 0 -ne "${INSTALL_EXIT_CODE}" ] || ! command -v apidiff >/dev/null 2>&1; then
        printf 'PROTOCOL\tINSTALL-FAILED\n'
        printf '%s\n' "${INSTALL_OUTPUT}" | tail -5 | awk '{ print "PROTOCOL\tDETAIL\t" $0 }' | tr -d '\r'
        exit 0
    fi
fi

SEAM_TOOL_BINARY="/tmp/melody-seam-door-list"
SEAM_TOOL_OUTPUT="$(cd /app/.dev/validate/typecheck && GOWORK=off go build -o "${SEAM_TOOL_BINARY}" ./interfaces 2>&1)"
SEAM_TOOL_BUILT=$?

WORKSPACE_MODULE_TABLE="$(cd /app && go list -m -json 2>/dev/null | awk -F'"' '
    /^\t"Path": / { path = $4 }
    /^\t"Dir": /  { print path "\t" $4 }
')"
WORKSPACE_GO_VERSION="$(cd /app && go work edit -json 2>/dev/null | awk -F'"' '/^\t"Go": / { print $4; exit }')"

module_path_of_directory() {
    (cd "${1}" && GOWORK=off go mod edit -json 2>/dev/null) | awk '
        /^\t"Module": \{/ { section = "module"; next }
        /^\t"[A-Za-z]+":/ { section = "other"; next }
        section == "module" && /^\t\t"Path": / { line = $0; sub(/^[^:]*:[ ]*/, "", line); gsub(/[",]/, "", line); print line; exit }
    '
}

melody_requirements_of_directory() {
    (cd "${1}" && GOWORK=off go mod edit -json 2>/dev/null) | awk '
        /^\t"Require": \[/ { section = "require"; next }
        /^\t"[A-Za-z]+":/  { section = "other"; next }
        section == "require" && /^\t\t\t"Path": / { line = $0; sub(/^[^:]*:[ ]*/, "", line); gsub(/[",]/, "", line); if (index(line, "github.com/precision-soft/melody") == 1) print line }
    '
}

build_workspace_for() {
    WORKSPACE_DIRECTORY="${1}"
    MODULE_DIRECTORY="${2}"
    rm -rf "${WORKSPACE_DIRECTORY}"
    mkdir -p "${WORKSPACE_DIRECTORY}"
    MEMBER_LIST="${MODULE_DIRECTORY}"
    PENDING_LIST="$(melody_requirements_of_directory "${MODULE_DIRECTORY}")"
    SEEN_LIST=""
    while [ -n "${PENDING_LIST}" ]; do
        REQUIRED_PATH="$(printf '%s\n' "${PENDING_LIST}" | sed -n 1p)"
        PENDING_LIST="$(printf '%s\n' "${PENDING_LIST}" | sed 1d)"
        [ -n "${REQUIRED_PATH}" ] || continue
        case "${SEEN_LIST}" in *"|${REQUIRED_PATH}|"*) continue ;; esac
        SEEN_LIST="${SEEN_LIST}|${REQUIRED_PATH}|"
        REQUIRED_DIRECTORY="$(printf '%s\n' "${WORKSPACE_MODULE_TABLE}" | awk -F'\t' -v path="${REQUIRED_PATH}" '$1 == path { print $2; exit }')"
        [ -n "${REQUIRED_DIRECTORY}" ] || continue
        MEMBER_LIST="${MEMBER_LIST}
${REQUIRED_DIRECTORY}"
        PENDING_LIST="${PENDING_LIST}
$(melody_requirements_of_directory "${REQUIRED_DIRECTORY}")"
    done
    {
        printf 'go %s\n\nuse (\n' "${WORKSPACE_GO_VERSION}"
        printf '%s\n' "${MEMBER_LIST}" | awk 'NF && !seen[$0]++ { print "\t" $0 }'
        printf ')\n'
    } >"${WORKSPACE_DIRECTORY}/go.work"
    if [ -f /app/go.work.sum ]; then
        cp /app/go.work.sum "${WORKSPACE_DIRECTORY}/go.work.sum"
    fi
}

for INPUT_LINE in "$@"; do
    [ -n "${INPUT_LINE}" ] || continue
    MODULE_PATH="$(printf '%s' "${INPUT_LINE}" | cut -f1)"
    NEW_MODULE_PATH="$(printf '%s' "${INPUT_LINE}" | cut -f2)"
    OLD_SPEC="$(printf '%s' "${INPUT_LINE}" | cut -f3)"

    case "${OLD_SPEC}" in
        dir:*)
            OLD_DIRECTORY="/app/${OLD_SPEC#dir:}"
            OLD_MODULE_PATH="$(module_path_of_directory "${OLD_DIRECTORY}")"
            if [ -z "${OLD_MODULE_PATH}" ]; then
                printf '%s\tERROR\tthe old side %s declares no readable module path\n' "${MODULE_PATH}" "${OLD_DIRECTORY}"
                continue
            fi
            build_workspace_for /tmp/apidiff-old-workspace "${OLD_DIRECTORY}"
            OLD_GOWORK="/tmp/apidiff-old-workspace/go.work"
            OLD_GOFLAGS="${GOFLAGS-}"
            ;;
        *)
            OLD_GOWORK="off"
            OLD_MODULE_PATH="${OLD_SPEC%@*}"
            DOWNLOAD="$(cd "/app/${MODULE_PATH}" && GOWORK=off go mod download -json "${OLD_SPEC}" 2>&1)"
            OLD_DIRECTORY="$(printf '%s\n' "${DOWNLOAD}" | awk -F'"' '/^\t"Dir": / { print $4; exit }')"
            if [ -z "${OLD_DIRECTORY}" ] || [ ! -d "${OLD_DIRECTORY}" ]; then
                printf '%s\tERROR\tcould not fetch %s: %s\n' "${MODULE_PATH}" "${OLD_SPEC}" "$(printf '%s' "${DOWNLOAD}" | tr '\t\n' '  ' | tail -c 600)"
                continue
            fi
            rm -rf /tmp/apidiff-old-module
            cp -R "${OLD_DIRECTORY}" /tmp/apidiff-old-module && chmod -R u+w /tmp/apidiff-old-module
            OLD_DIRECTORY="/tmp/apidiff-old-module"
            OLD_GOFLAGS="${GOFLAGS:+${GOFLAGS} }-mod=mod"
            ;;
    esac

    EXPORT_FILE="/tmp/apidiff-old.export"
    rm -f "${EXPORT_FILE}"
    EXPORT_OUTPUT="$(cd "${OLD_DIRECTORY}" && GOWORK="${OLD_GOWORK}" GOFLAGS="${OLD_GOFLAGS}" apidiff -m -w "${EXPORT_FILE}" "${OLD_MODULE_PATH}" 2>&1)"
    if [ 0 -ne $? ] || [ ! -s "${EXPORT_FILE}" ]; then
        printf '%s\tERROR\tcould not read the old surface of %s in %s: %s\n' "${MODULE_PATH}" "${OLD_MODULE_PATH}" "${OLD_DIRECTORY}" "$(printf '%s' "${EXPORT_OUTPUT}" | grep -v '^Ignoring internal package' | tr '\t\n' '  ' | tail -c 600)"
        continue
    fi

    build_workspace_for /tmp/apidiff-new-workspace "/app/${MODULE_PATH}"

    REPORT_FILE="/tmp/apidiff-report.txt"
    ERROR_FILE="/tmp/apidiff-error.txt"
    ATTEMPT_NUMBER=0
    CONTESTED_LIST=""
    while [ "${ATTEMPT_NUMBER}" -lt 40 ]; do
        ATTEMPT_NUMBER=$((ATTEMPT_NUMBER + 1))
        (cd "/app/${MODULE_PATH}" && GOWORK=/tmp/apidiff-new-workspace/go.work apidiff -m "${EXPORT_FILE}" "${NEW_MODULE_PATH}" >"${REPORT_FILE}" 2>"${ERROR_FILE}")
        EXIT_CODE=$?
        if [ 0 -ne "${EXIT_CODE}" ]; then
            break
        fi
        CONTESTED_LIST="$(awk '
            /^- / {
                line = substr($0, 3)
                separator = index(line, ": ")
                if (0 == separator) next
                object = substr(line, 1, separator - 1)
                change = substr(line, separator + 2)
                name = object
                sub(/^.*[.\/]/, "", name)
                if (change == "changed from " name " to " name) print object
            }' "${REPORT_FILE}")"
        if [ -z "${CONTESTED_LIST}" ]; then
            break
        fi
    done
    if [ 0 -ne "${EXIT_CODE}" ]; then
        printf '%s\tERROR\tapidiff exited %s comparing %s: %s\n' "${MODULE_PATH}" "${EXIT_CODE}" "${NEW_MODULE_PATH}" "$(grep -v '^Ignoring internal package' "${ERROR_FILE}" | tr '\t\n' '  ' | tail -c 600)"
        continue
    fi
    if [ -n "${CONTESTED_LIST}" ]; then
        printf '%s\tERROR\tapidiff resolved a contested type correspondence the wrong way in every one of %s runs, reporting %s as changed from its own name to its own name — the reading is not deterministic for this module and cannot be filed\n' "${MODULE_PATH}" "${ATTEMPT_NUMBER}" "$(printf '%s' "${CONTESTED_LIST}" | tr '\n' ' ')"
        continue
    fi

    SEAM_DOOR_LIST=""
    case "${MODULE_PATH}" in
        v4|*/v4)
            if [ 0 -ne "${SEAM_TOOL_BUILT}" ]; then
                printf '%s\tERROR\tthe seam door lister under .dev/validate/typecheck/interfaces did not build: %s\n' "${MODULE_PATH}" "$(printf '%s' "${SEAM_TOOL_OUTPUT}" | tr '\t\n' '  ' | tail -c 600)"
                continue
            fi
            NEW_SEAM_OUTPUT="$(cd "/app/${MODULE_PATH}" && GOWORK=/tmp/apidiff-new-workspace/go.work "${SEAM_TOOL_BINARY}" -seam-doors 2>&1)"
            if [ 0 -ne $? ]; then
                printf '%s\tERROR\tthe seam doors of %s could not be read: %s\n' "${MODULE_PATH}" "${NEW_MODULE_PATH}" "$(printf '%s' "${NEW_SEAM_OUTPUT}" | tr '\t\n' '  ' | tail -c 600)"
                continue
            fi
            OLD_SEAM_OUTPUT="$(cd "${OLD_DIRECTORY}" && GOWORK="${OLD_GOWORK}" GOFLAGS="${OLD_GOFLAGS}" "${SEAM_TOOL_BINARY}" -seam-doors 2>&1)"
            if [ 0 -ne $? ]; then
                printf '%s\tERROR\tthe seam doors of %s could not be read: %s\n' "${MODULE_PATH}" "${OLD_SPEC}" "$(printf '%s' "${OLD_SEAM_OUTPUT}" | tr '\t\n' '  ' | tail -c 600)"
                continue
            fi
            SEAM_DOOR_LIST="$(printf '%s\n%s\n' "${NEW_SEAM_OUTPUT}" "${OLD_SEAM_OUTPUT}" | awk 'NF' | sort -u)"
            ;;
    esac

    printf '%s\tOLD\t%s\n' "${MODULE_PATH}" "${OLD_SPEC}"
    printf '%s\tATTEMPTS\t%s\n' "${MODULE_PATH}" "${ATTEMPT_NUMBER}"

    tr '\t' ' ' <"${REPORT_FILE}" | tr -d '\r' | awk -v module="${MODULE_PATH}" -v newpath="${NEW_MODULE_PATH}" -v oldpath="${OLD_MODULE_PATH}" -v workspace="$(printf '%s\n' "${WORKSPACE_MODULE_TABLE}" | cut -f1)" -v seamdoors="${SEAM_DOOR_LIST}" '
        BEGIN {
            seamcount = split(seamdoors, seamentry, "\n")
            for (i = 1; i <= seamcount; i++) {
                if ("" != seamentry[i]) {
                    seam[seamentry[i]] = 1
                }
            }
            count = split(workspace, entry, "\n")
            for (i = 1; i <= count; i++) {
                if ("" == entry[i]) {
                    continue
                }
                if (entry[i] != newpath && index(entry[i], newpath "/") == 1) {
                    foreign[entry[i]] = 1
                }
                if (entry[i] != oldpath && index(entry[i], oldpath "/") == 1) {
                    foreign[entry[i]] = 1
                }
            }
            section = ""
        }
        function package_of(object, base,    rest, parts, count, last, dot) {
            if (object ~ /^package /) {
                return substr(object, 9)
            }
            if (object ~ /^\.\//) {
                rest = substr(object, 3)
                count = split(rest, parts, "/")
                last = parts[count]
                dot = index(last, ".")
                if (0 == dot) {
                    return base "/" rest
                }
                return base "/" substr(rest, 1, length(rest) - length(last) + dot - 1)
            }
            return base
        }
        function replace_all(text, from, to,    result, position) {
            result = ""
            while (0 != (position = index(text, from))) {
                result = result substr(text, 1, position - 1) to
                text = substr(text, position + length(from))
            }
            return result text
        }
        function is_foreign(package_path,    key) {
            for (key in foreign) {
                if (package_path == key || index(package_path, key "/") == 1) {
                    return 1
                }
            }
            return 0
        }
        /^Incompatible changes:$/ { section = "incompatible"; next }
        /^Compatible changes:$/ { section = "compatible"; next }
        /^- / {
            line = substr($0, 3)
            separator = index(line, ": ")
            if (0 == separator || "" == section) {
                print module "\tUNPARSED\t" $0
                next
            }
            object = substr(line, 1, separator - 1)
            change = substr(line, separator + 2)
            package_path = package_of(object, newpath)
            if (object ~ /^package / && index(package_path, oldpath "/") == 1 && index(package_path, newpath "/") != 1) {
                base = oldpath
            } else {
                base = newpath
            }
            if (is_foreign(package_path)) {
                print module "\tFOREIGN\t" package_path
                next
            }
            if (object ~ /^package /) {
                if (package_path == base) {
                    object = "package ."
                } else {
                    object = "package ./" substr(package_path, length(base) + 2)
                }
            }
            if (object in seam) {
                print module "\tSEAM\t" object
                next
            }
            if (newpath != oldpath) {
                change = replace_all(change, newpath, oldpath)
            }
            print module "\tCHANGE\t" section "\t" object "\t" change
            next
        }
        /^! second, different message for obj / {
            detail = substr($0, length("! second, different message for obj ") + 1)
            marker = index(detail, ", isNew ")
            if (0 == marker) { print module "\tUNPARSED\t" $0; next }
            objectDescription = substr(detail, 1, marker - 1)
            rest = substr(detail, marker + 8)
            isNew = (index(rest, "true") == 1)
            partMarker = index(rest, ", part \"")
            if (0 == partMarker) { print module "\tUNPARSED\t" $0; next }
            part = substr(rest, partMarker + 8)
            sub(/"$/, "", part)
            if ("" != part) { print module "\tUNPARSED\t" $0; next }
            split(objectDescription, descriptionField, " ")
            qualified = descriptionField[2]
            noteBase = oldpath
            if (1 == isNew) { noteBase = newpath }
            if (qualified == noteBase) {
                noteObject = "package ."
            } else if (index(qualified, noteBase "/") == 1) {
                noteObject = "./" substr(qualified, length(noteBase) + 2)
            } else if (index(qualified, noteBase ".") == 1) {
                noteObject = substr(qualified, length(noteBase) + 2)
            } else {
                print module "\tUNPARSED\t" $0
                next
            }
            noteState = "open"
            next
        }
        /^  first:  / {
            if ("open" != noteState) { print module "\tUNPARSED\t" $0; next }
            noteFirst = substr($0, length("  first:  ") + 1)
            next
        }
        /^  second: / {
            if ("open" != noteState) { print module "\tUNPARSED\t" $0; next }
            noteSecond = substr($0, length("  second: ") + 1)
            if (newpath != oldpath) {
                noteFirst = replace_all(noteFirst, newpath, oldpath)
                noteSecond = replace_all(noteSecond, newpath, oldpath)
            }
            if (!(noteObject in seam)) {
                print module "\tDOUBLE\t" noteObject "\t" noteFirst "\t" noteSecond
            }
            noteState = ""
            noteFirst = ""
            noteSecond = ""
            next
        }
        /^! / || /^  / { print module "\tUNPARSED\t" $0; next }
        NF { print module "\tUNPARSED\t" $0 }
    '
    printf '%s\tCOMPARED\n' "${MODULE_PATH}"
done
CONTAINER_SCRIPT
}

read_measured_fact_list() {
    printf '%s\n' "${1}" | awk -F'\t' '
        $2 == "DOUBLE" && NF >= 5 {
            first = $4
            second = $5
            joined = (first < second) ? first " || " second : second " || " first
            doubled[$1 "\t" $3] = joined
            next
        }
        $2 == "CHANGE" && NF >= 5 { line[++count] = $1 "\t" $3 "\t" $4 "\t" $5 }
        END {
            for (index_number = 1; index_number <= count; index_number++) {
                split(line[index_number], field, "\t")
                key = field[1] "\t" field[3]
                if (key in doubled) {
                    print field[1] "\t" field[2] "\t" field[3] "\t" doubled[key]
                } else {
                    print line[index_number]
                }
            }
        }
    ' | sort -u
}

read_doubled_key_list() {
    printf '%s\n' "${1}" | awk -F'\t' '$2 == "DOUBLE" && NF >= 5 { print $1 "\t" $3 }' | sort -u
}

verify_protocol() {
    local OUTPUT_STRING="${1}"
    local EXPECTED_COUNT_NUMBER="${2}"

    if grep -Fxq $'PROTOCOL\tINSTALL-FAILED' <<<"${OUTPUT_STRING}"; then
        printf '%s\n' "${OUTPUT_STRING}" | grep $'^PROTOCOL\tDETAIL\t' | cut -f3- || true
        fail "apidiff is not installed in the ${SERVICE_NAME_STRING} container and installing golang.org/x/exp/cmd/apidiff@${APIDIFF_VERSION_STRING} failed (the tool's last lines are above) — the band cannot run, and reporting success here would mean it silently contributed nothing"
    fi

    local ERROR_LINE_LIST_STRING
    ERROR_LINE_LIST_STRING="$(printf '%s\n' "${OUTPUT_STRING}" | grep $'\tERROR\t' || true)"
    if [[ "" != "${ERROR_LINE_LIST_STRING}" ]]; then
        printf '%s\n' "${ERROR_LINE_LIST_STRING}" | cut -f1,3- | sed 's/^/    /'
        fail "the comparison of the module(s) above did not run — that is the proxy, the toolchain or apidiff failing, never a surface finding; the band cannot answer its question and a pass here would mean it silently contributed nothing"
    fi

    local UNPARSED_LINE_LIST_STRING
    UNPARSED_LINE_LIST_STRING="$(printf '%s\n' "${OUTPUT_STRING}" | grep $'\tUNPARSED\t' || true)"
    if [[ "" != "${UNPARSED_LINE_LIST_STRING}" ]]; then
        printf '%s\n' "${UNPARSED_LINE_LIST_STRING}" | cut -f1,3- | sed 's/^/    /'
        fail "apidiff printed the line(s) above in a form this reader does not recognise — a row the band did not read is a row it cannot file, so the reader has to learn the form before the run can pass"
    fi

    local COMPARED_COUNT_NUMBER
    COMPARED_COUNT_NUMBER="$(printf '%s\n' "${OUTPUT_STRING}" | grep -c $'\tCOMPARED$' || true)"
    if [[ "${COMPARED_COUNT_NUMBER}" -ne "${EXPECTED_COUNT_NUMBER}" ]]; then
        fail "${COMPARED_COUNT_NUMBER} of ${EXPECTED_COUNT_NUMBER} module(s) reported a comparison — a module that vanished from the run is not a module whose surface held"
    fi

    local FOREIGN_LINE_LIST_STRING
    FOREIGN_LINE_LIST_STRING="$(printf '%s\n' "${OUTPUT_STRING}" | grep $'\tFOREIGN\t' || true)"
    if [[ "" != "${FOREIGN_LINE_LIST_STRING}" ]]; then
        printf '%s\n' "${FOREIGN_LINE_LIST_STRING}" | cut -f1,3- | sed 's/^/    /'
        fail "the package(s) above belong to another workspace module beneath the compared one and still reached the report — the per-module workspace did not isolate the module, and a surface read over a stranger's packages is not the module's surface"
    fi

    printf '%s\n' "${OUTPUT_STRING}" | awk -F'\t' '$2 == "ATTEMPTS" && $3 > 1 { print $1 "\t" $3 }' |
        while IFS=$'\t' read -r RETRIED_MODULE_STRING ATTEMPT_COUNT_STRING; do
            println "    ${RETRIED_MODULE_STRING}: apidiff needed ${ATTEMPT_COUNT_STRING} runs to resolve a contested type correspondence by name" >&2
        done

    local DOUBLED_KEY_LIST_STRING
    DOUBLED_KEY_LIST_STRING="$(read_doubled_key_list "${OUTPUT_STRING}")"
    if [[ "" != "${DOUBLED_KEY_LIST_STRING}" ]]; then
        local CHANGE_KEY_LIST_STRING
        CHANGE_KEY_LIST_STRING="$(printf '%s\n' "${OUTPUT_STRING}" | awk -F'\t' '$2 == "CHANGE" && NF >= 5 { print $1 "\t" $4 }' | sort -u)"
        local ORPHAN_KEY_LIST_STRING
        ORPHAN_KEY_LIST_STRING="$(comm -23 <(printf '%s\n' "${DOUBLED_KEY_LIST_STRING}") <(printf '%s\n' "${CHANGE_KEY_LIST_STRING}") || true)"
        if [[ "" != "${ORPHAN_KEY_LIST_STRING}" ]]; then
            printf '%s\n' "${ORPHAN_KEY_LIST_STRING}" | sed 's/^/    /'
            fail "apidiff reported two messages for the object(s) above and no row for them at all — both facts would be lost, so the reader has to learn how that object reaches the report before the run can pass"
        fi

        while IFS=$'\t' read -r DOUBLED_MODULE_STRING DOUBLED_OBJECT_STRING; do
            if [[ "" = "${DOUBLED_MODULE_STRING}" ]]; then
                continue
            fi
            println "    ${DOUBLED_MODULE_STRING}: apidiff reported two different messages for ${DOUBLED_OBJECT_STRING} and kept only the second; the row carries both" >&2
        done <<<"${DOUBLED_KEY_LIST_STRING}"
    fi
}

get_old_spec_of_module() {
    local MODULE_PATH_STRING="${1:?}"
    awk -F'\t' -v module="${MODULE_PATH_STRING}" '$1 == module && $2 == "OLD" { print $3; exit }' <<<"${COMPARISON_OUTPUT_STRING}"
}

is_contract_line_module() {
    local MODULE_RELATIVE_PATH_STRING="${1:?}"

    [[ "v4" = "${MODULE_RELATIVE_PATH_STRING}" || "${MODULE_RELATIVE_PATH_STRING}" =~ ^integrations/.+/v4$ ]]
}

read_contract_row_list() {
    local CONTRACT_PATH_STRING="${1:?}"

    awk '
        function trim(text) {
            gsub(/^[ \t]+|[ \t]+$/, "", text)
            return text
        }
        /^## / {
            module = ""
            if (match($0, /^## Module `[^`]+`$/)) {
                module = substr($0, 12, length($0) - 12)
            }
            next
        }
        /^\|/ {
            if ($0 ~ /^\| *Interface *\|/ || $0 ~ /^\|[-| :]+\|$/) {
                next
            }
            if ("" == module) {
                print "MALFORMED\t" NR "\ta table row outside a `## Module `<dir>`` section names no module"
                next
            }
            line = $0
            sub(/^\|/, "", line)
            sub(/\|[ \t]*$/, "", line)
            cellCount = split(line, cell, "|")
            if (3 != cellCount) {
                print "MALFORMED\t" NR "\ta row has " cellCount " cell(s), not the three of interface, class and reason"
                next
            }
            interfaceCell = trim(cell[1])
            class = trim(cell[2])
            reason = trim(cell[3])
            name = ""
            if (match(interfaceCell, /`[^`]+`/)) {
                name = substr(interfaceCell, RSTART + 1, RLENGTH - 2)
            }
            link = ""
            if (match(interfaceCell, /\]\([^)]+\)/)) {
                link = substr(interfaceCell, RSTART + 2, RLENGTH - 3)
            }
            if ("" == name) {
                print "MALFORMED\t" NR "\tthe interface cell names no interface in backticks"
                next
            }
            if ("" == class) {
                print "MALFORMED\t" NR "\t" name " has an empty class — a row has to say framework or application"
                next
            }
            if ("framework" != class && "application" != class) {
                print "MALFORMED\t" NR "\t" name " has the unknown class \"" class "\" — a row has to say framework or application"
                next
            }
            if ("" == reason) {
                print "MALFORMED\t" NR "\t" name " has an empty reason — a class nobody can review is not a decision"
                next
            }
            if ((module "\t" name) in seen) {
                print "MALFORMED\t" NR "\t" name " in " module " has a second row (the first is line " seen[module "\t" name] ") — one interface has one class"
                next
            }
            seen[module "\t" name] = NR
            print "ROW\t" module "\t" name "\t" class "\t" reason "\t" link "\t" NR
        }
    ' "${CONTRACT_PATH_STRING}"
}

read_valid_contract_row_list() {
    local CONTRACT_PATH_STRING="${1:?}"
    local CONTRACT_LABEL_STRING="${2:?}"

    if [[ ! -f "${CONTRACT_PATH_STRING}" ]]; then
        fail "the contract list ${CONTRACT_LABEL_STRING} does not exist — the classes of the fourth major's interfaces are read from it"
    fi

    local ROW_LIST_STRING
    ROW_LIST_STRING="$(read_contract_row_list "${CONTRACT_PATH_STRING}")"

    local MALFORMED_LIST_STRING
    MALFORMED_LIST_STRING="$(awk -F'\t' '$1 == "MALFORMED" { print "    " label ":" $2 ": " $3 }' label="${CONTRACT_LABEL_STRING}" <<<"${ROW_LIST_STRING}")"
    if [[ "" != "${MALFORMED_LIST_STRING}" ]]; then
        printf '%s\n' "${MALFORMED_LIST_STRING}" >&2
        fail "the contract list ${CONTRACT_LABEL_STRING} carries the malformed row(s) above — fix each one before the list can be read"
    fi

    awk -F'\t' '$1 == "ROW"' <<<"${ROW_LIST_STRING}"
}

list_module_interface_list() {
    docker_compose_no_log exec -T -e "LIST_GOWORK=${INTERFACE_LIST_GOWORK_STRING:-}" "${SERVICE_NAME_STRING}" sh -s -- "$@" <<'CONTAINER_SCRIPT'
set -u
if [ -n "${LIST_GOWORK}" ]; then
    export GOWORK="${LIST_GOWORK}"
fi
TOOL_BINARY="/tmp/melody-interface-list"
BUILD_OUTPUT="$(cd /app/.dev/validate/typecheck && GOWORK=off go build -o "${TOOL_BINARY}" ./interfaces 2>&1)"
if [ 0 -ne $? ]; then
    printf 'PROTOCOL\tTOOL-FAILED\t%s\n' "$(printf '%s' "${BUILD_OUTPUT}" | tr '\t\n' '  ' | tail -c 600)"
    exit 0
fi
for MODULE_PATH in "$@"; do
    [ -n "${MODULE_PATH}" ] || continue
    LIST_OUTPUT="$(cd "/app/${MODULE_PATH}" && "${TOOL_BINARY}" 2>&1)"
    if [ 0 -ne $? ]; then
        printf '%s\tLISTERROR\t%s\n' "${MODULE_PATH}" "$(printf '%s' "${LIST_OUTPUT}" | tr '\t\n' '  ' | tail -c 600)"
        continue
    fi
    printf '%s\n' "${LIST_OUTPUT}" | awk -F'\t' -v module="${MODULE_PATH}" 'NF >= 2 { print module "\tINTERFACE\t" $1 "\t" $2 } NF >= 3 { print module "\tALIAS\t" $3 "\t" $1 }'
    printf '%s\tLISTED\n' "${MODULE_PATH}"
done
CONTAINER_SCRIPT
}

check_contract_completeness() {
    local CONTRACT_MODULE_LIST=()
    local MODULE_RELATIVE_PATH_STRING
    for MODULE_RELATIVE_PATH_STRING in "$@"; do
        if is_contract_line_module "${MODULE_RELATIVE_PATH_STRING}"; then
            CONTRACT_MODULE_LIST+=("${MODULE_RELATIVE_PATH_STRING}")
        fi
    done

    if [[ 0 -eq "${#CONTRACT_MODULE_LIST[@]}" ]]; then
        return 0
    fi

    local CONTRACT_ROW_LIST_STRING
    CONTRACT_ROW_LIST_STRING="$(read_valid_contract_row_list "${CONTRACT_FILE_PATH}" "${CONTRACT_FILE_RELATIVE_PATH}")"

    local INTERFACE_OUTPUT_STRING
    INTERFACE_OUTPUT_STRING="$(list_module_interface_list "${CONTRACT_MODULE_LIST[@]}")"
    CONTRACT_INTERFACE_OUTPUT_STRING="${INTERFACE_OUTPUT_STRING}"

    if grep -q $'^PROTOCOL\tTOOL-FAILED\t' <<<"${INTERFACE_OUTPUT_STRING}"; then
        printf '%s\n' "${INTERFACE_OUTPUT_STRING}" | grep $'^PROTOCOL\tTOOL-FAILED\t' | cut -f3- | sed 's/^/    /' >&2
        fail "the interface lister under .dev/validate/typecheck/interfaces did not build — without it no v4-line module's interfaces are read, and a complete list would be vouched for unread"
    fi

    local LISTERROR_LIST_STRING
    LISTERROR_LIST_STRING="$(printf '%s\n' "${INTERFACE_OUTPUT_STRING}" | grep $'\tLISTERROR\t' || true)"
    if [[ "" != "${LISTERROR_LIST_STRING}" ]]; then
        printf '%s\n' "${LISTERROR_LIST_STRING}" | cut -f1,3- | sed 's/^/    /' >&2
        fail "the interfaces of the module(s) above could not be read — a module that does not type-check gives no list, and a list nobody read is not complete"
    fi

    local LISTED_COUNT_NUMBER
    LISTED_COUNT_NUMBER="$(printf '%s\n' "${INTERFACE_OUTPUT_STRING}" | grep -c $'\tLISTED$' || true)"
    if [[ "${LISTED_COUNT_NUMBER}" -ne "${#CONTRACT_MODULE_LIST[@]}" ]]; then
        fail "${LISTED_COUNT_NUMBER} of ${#CONTRACT_MODULE_LIST[@]} v4-line module(s) reported their interfaces — a module that vanished from the run is not a module whose list held"
    fi

    local FAILURE_LIST_STRING
    FAILURE_LIST_STRING="$(awk -F'\t' -v contract="${CONTRACT_FILE_RELATIVE_PATH}" -v selected="$(printf '%s\n' "${CONTRACT_MODULE_LIST[@]}")" -v discovered="${DISCOVERED_MODULE_LIST_STRING}" '
        BEGIN {
            count = split(selected, entry, "\n")
            for (i = 1; i <= count; i++) {
                if ("" != entry[i]) {
                    isSelected[entry[i]] = 1
                }
            }
            count = split(discovered, entry, "\n")
            for (i = 1; i <= count; i++) {
                if (entry[i] == "v4" || entry[i] ~ /^integrations\/.+\/v4$/) {
                    isLine[entry[i]] = 1
                }
            }
        }
        $1 == "ROW" {
            key = $2 "\t" $3
            rowClass[key] = $4
            rowLink[key] = $6
            rowLine[key] = $7
            rowModule[key] = $2
            next
        }
        $2 == "INTERFACE" {
            key = $1 "\t" $3
            declared[key] = $4
            next
        }
        END {
            for (key in rowClass) {
                split(key, part, "\t")
                if (!(part[1] in isLine)) {
                    print "    " contract ":" rowLine[key] ": the row " part[2] " names the module " part[1] ", which is not a v4-line module this band discovers: delete the row or the section"
                    continue
                }
                if (!(part[1] in isSelected)) {
                    continue
                }
                if (!(key in declared)) {
                    print "    " contract ":" rowLine[key] ": " part[1] " " part[2] " — the row names nothing: delete it"
                    continue
                }
                if ("v4" == part[1]) {
                    expected = "../" declared[key]
                } else {
                    expected = "../../" part[1] "/" declared[key]
                }
                if (rowLink[key] != expected) {
                    print "    " contract ":" rowLine[key] ": " part[1] " " part[2] " links \"" rowLink[key] "\" and is declared in " part[1] "/" declared[key] ": link it as " expected
                }
            }
            for (key in declared) {
                if (!(key in rowClass)) {
                    split(key, part, "\t")
                    print "    " part[1] " " part[2] " (declared in " part[1] "/" declared[key] ") has no row: add a row to " contract
                }
            }
        }
    ' <(printf '%s\n' "${CONTRACT_ROW_LIST_STRING}") <(printf '%s\n' "${INTERFACE_OUTPUT_STRING}") | sort)"
    if [[ "" != "${FAILURE_LIST_STRING}" ]]; then
        printf '%s\n' "${FAILURE_LIST_STRING}" >&2
        fail "the exported interfaces of the v4-line module(s) and ${CONTRACT_FILE_RELATIVE_PATH} disagree — every interface has one row with its class and reason, and every row names an interface the module declares"
    fi

    for MODULE_RELATIVE_PATH_STRING in "${CONTRACT_MODULE_LIST[@]}"; do
        info "contract list: ${MODULE_RELATIVE_PATH_STRING} — $(awk -F'\t' -v module="${MODULE_RELATIVE_PATH_STRING}" '
            $1 == "ROW" && $2 == module { total++; if ("framework" == $4) framework++; else application++ }
            END { printf "%d interface(s), %d framework-implemented, %d application-implemented", total, framework, application }
        ' <<<"${CONTRACT_ROW_LIST_STRING}")"
    done
}

classify_contract_row_list() {
    local DECIDED_ROW_LIST_STRING="${1}"
    local CONTRACT_ROW_LIST_STRING="${2}"
    local CONTRACT_LABEL_STRING="${3:?}"
    local INTERFACE_LIST_STRING="${4:-}"

    awk -F'\t' -v contract="${CONTRACT_LABEL_STRING}" '
        FNR == 1 { fileIndex++ }
        1 == fileIndex {
            if ("ROW" == $1) {
                interfaceClass[$2 "\t" $3] = $4
            }
            next
        }
        2 == fileIndex {
            if ("ALIAS" == $2) {
                aliasOf[$1 "\t" $3] = $4
            }
            next
        }
        $2 != "incompatible" || $3 != "keep" { next }
        {
            module = $1
            object = $4
            change = $5
            isPackage = sub(/^\.\//, "", object)
            directory = ""
            rest = object
            slash = 0
            for (position = length(object); position > 0; position--) {
                if ("/" == substr(object, position, 1)) {
                    slash = position
                    break
                }
            }
            if (0 < slash) {
                directory = substr(object, 1, slash)
                rest = substr(object, slash + 1)
            }
            partCount = split(rest, part, ".")
            isMethodSetChange = 0
            if (1 == isPackage && 3 == partCount) {
                interface = directory part[1] "." part[2]
            } else if (0 == isPackage && 2 == partCount) {
                interface = part[1]
            } else if (1 == isPackage && 2 == partCount && change ~ /^changed from interface\{/) {
                interface = directory part[1] "." part[2]
                isMethodSetChange = 1
            } else if (0 == isPackage && 1 == partCount && change ~ /^changed from interface\{/) {
                interface = part[1]
                isMethodSetChange = 1
            } else {
                next
            }
            key = module "\t" interface
            if (!(key in interfaceClass) && (key in aliasOf)) {
                interface = aliasOf[key]
                key = module "\t" interface
            }
            if (!(key in interfaceClass)) {
                next
            }
            if ("application" == interfaceClass[key]) {
                print "REFUSED\t" module "\t" $4 "\t" change "\t" interface " is application-implemented (" contract "): a method added, removed or changed breaks every implementer — cut it, or move the capability to a new optional interface"
                next
            }
            if (1 == isMethodSetChange) {
                change = "changed"
                separator = index($5, "} to interface{")
                if (0 < separator) {
                    oldSet = substr($5, length("changed from interface{") + 1, separator - length("changed from interface{") - 1)
                    newSet = substr($5, separator + length("} to interface{"))
                    sub(/\}$/, "", newSet)
                    split("", newMember)
                    newCount = split(newSet, newPart, "; ")
                    for (i = 1; i <= newCount; i++) {
                        newMember[newPart[i]] = 1
                    }
                    oldCount = split(oldSet, oldPart, "; ")
                    kept = 1
                    for (i = 1; i <= oldCount; i++) {
                        if ("" != oldPart[i] && !(oldPart[i] in newMember)) {
                            kept = 0
                        }
                    }
                    if (1 == kept && newCount > oldCount) {
                        change = "added"
                    }
                }
            }
            if ("added" == change) {
                print "GROWN\t" module "\t" $4 "\t" change
                next
            }
            print "REFUSED\t" module "\t" $4 "\t" change "\t" interface " is framework-implemented (" contract "): a method removed or changed breaks every caller, who is owed it within the major — cut it"
        }
    ' <(printf '%s\n' "${CONTRACT_ROW_LIST_STRING}") <(printf '%s\n' "${INTERFACE_LIST_STRING}") <(printf '%s\n' "${DECIDED_ROW_LIST_STRING}")
}

report_contract_classification() {
    local CLASSIFICATION_LIST_STRING="${1}"

    local REFUSED_LIST_STRING
    REFUSED_LIST_STRING="$(awk -F'\t' '$1 == "REFUSED" { print "refused: " $2 " " $3 ": " $4 " — " $5 }' <<<"${CLASSIFICATION_LIST_STRING}")"
    local GROWN_LIST_STRING
    GROWN_LIST_STRING="$(awk -F'\t' '$1 == "GROWN" { print "    " $2 " " $3 ": " $4 }' <<<"${CLASSIFICATION_LIST_STRING}")"

    if [[ "" != "${GROWN_LIST_STRING}" ]]; then
        println ""
        println "framework-implemented contracts grown — MINOR, marked **Breaking** — $(grep -c . <<<"${GROWN_LIST_STRING}") row(s)"
        printf '%s\n' "${GROWN_LIST_STRING}"
    fi

    if [[ "" != "${REFUSED_LIST_STRING}" ]]; then
        println ""
        printf '%s\n' "${REFUSED_LIST_STRING}"
        return 1
    fi

    return 0
}

resolve_compare_side() {
    local SIDE_STRING="${1:?}"
    if [[ "${SIDE_STRING}" = *@* ]]; then
        printf '%s' "${SIDE_STRING}"
        return 0
    fi
    local RELATIVE_PATH_STRING="${SIDE_STRING#./}"
    RELATIVE_PATH_STRING="${RELATIVE_PATH_STRING%/}"
    if [[ ! -f "${REPOSITORY_ROOT_DIRECTORY_STRING}/${RELATIVE_PATH_STRING}/go.mod" ]]; then
        fail "${SIDE_STRING} is neither a path@version nor a module directory of this tree"
    fi
    printf 'dir:%s' "${RELATIVE_PATH_STRING}"
}

if [[ "compare" = "${MODE_STRING}" ]]; then
    OLD_SPEC_STRING="$(resolve_compare_side "${COMPARE_OLD_STRING}")"
    NEW_SPEC_STRING="$(resolve_compare_side "${COMPARE_NEW_STRING}")"
    if [[ "${NEW_SPEC_STRING}" != dir:* ]]; then
        fail "NEW has to be a module directory of this tree — the new side is what the worktree publishes"
    fi
    NEW_RELATIVE_PATH_STRING="${NEW_SPEC_STRING#dir:}"

    DECLARATION_OUTPUT_STRING="$(read_module_path_list "${NEW_RELATIVE_PATH_STRING}")"
    NEW_MODULE_PATH_STRING="$(awk -F'\t' '$2 == "MODULE" { print $3; exit }' <<<"${DECLARATION_OUTPUT_STRING}")"
    if [[ "" = "${NEW_MODULE_PATH_STRING}" ]]; then
        printf '%s\n' "${DECLARATION_OUTPUT_STRING}" | sed 's/^/    /'
        fail "the toolchain could not read the module declaration of ${NEW_RELATIVE_PATH_STRING}"
    fi

    COMPARISON_OUTPUT_STRING="$(run_comparisons "${NEW_RELATIVE_PATH_STRING}"$'\t'"${NEW_MODULE_PATH_STRING}"$'\t'"${OLD_SPEC_STRING}")"
    verify_protocol "${COMPARISON_OUTPUT_STRING}" 1

    MEASURED_FACT_LIST_STRING="$(read_measured_fact_list "${COMPARISON_OUTPUT_STRING}")"
    INCOMPATIBLE_COUNT_NUMBER="$(printf '%s\n' "${MEASURED_FACT_LIST_STRING}" | awk -F'\t' '$2 == "incompatible"' | grep -c . || true)"
    COMPATIBLE_COUNT_NUMBER="$(printf '%s\n' "${MEASURED_FACT_LIST_STRING}" | awk -F'\t' '$2 == "compatible"' | grep -c . || true)"
    info "${NEW_RELATIVE_PATH_STRING} against ${COMPARE_OLD_STRING}: ${INCOMPATIBLE_COUNT_NUMBER} incompatible, ${COMPATIBLE_COUNT_NUMBER} compatible"
    printf '%s\n' "${MEASURED_FACT_LIST_STRING}" | awk -F'\t' 'NF >= 4 { print $1 " ~ " $2 " ~ " $3 " ~ " $4 }'

    COMPARE_CONTRACT_PATH_STRING=""
    if [[ "" != "${COMPARE_INTERFACES_FILE_STRING}" ]]; then
        COMPARE_CONTRACT_PATH_STRING="${COMPARE_INTERFACES_FILE_STRING}"
    elif is_contract_line_module "${NEW_RELATIVE_PATH_STRING}"; then
        COMPARE_CONTRACT_PATH_STRING="${CONTRACT_FILE_RELATIVE_PATH}"
    fi
    if [[ "" != "${COMPARE_CONTRACT_PATH_STRING}" ]]; then
        COMPARE_CONTRACT_ROW_LIST_STRING="$(read_valid_contract_row_list "${COMPARE_CONTRACT_PATH_STRING}" "${COMPARE_CONTRACT_PATH_STRING}")"
        if ! is_contract_line_module "${NEW_RELATIVE_PATH_STRING}"; then
            INTERFACE_LIST_GOWORK_STRING="off"
        fi
        COMPARE_INTERFACE_OUTPUT_STRING="$(list_module_interface_list "${NEW_RELATIVE_PATH_STRING}")"
        INTERFACE_LIST_GOWORK_STRING=""
        if ! grep -q $'\tLISTED$' <<<"${COMPARE_INTERFACE_OUTPUT_STRING}"; then
            printf '%s\n' "${COMPARE_INTERFACE_OUTPUT_STRING}" | sed 's/^/    /' >&2
            fail "the interfaces of ${NEW_RELATIVE_PATH_STRING} could not be read — the classification maps an alias's measured name through them"
        fi
        CLASSIFICATION_LIST_STRING="$(classify_contract_row_list "$(awk -F'\t' 'NF >= 4 { print $1 "\t" $2 "\tkeep\t" $3 "\t" $4 }' <<<"${MEASURED_FACT_LIST_STRING}")" "${COMPARE_CONTRACT_ROW_LIST_STRING}" "${COMPARE_CONTRACT_PATH_STRING}" "${COMPARE_INTERFACE_OUTPUT_STRING}")"
        if ! report_contract_classification "${CLASSIFICATION_LIST_STRING}"; then
            fail "the row(s) above change a method of an interface ${COMPARE_CONTRACT_PATH_STRING} does not let change within the major"
        fi
    fi
    exit 0
fi

MODULE_RELATIVE_PATH_LIST=()
while IFS= read -r MODULE_RELATIVE_PATH_STRING; do
    if [[ "" = "${MODULE_RELATIVE_PATH_STRING}" ]]; then
        continue
    fi
    MODULE_RELATIVE_PATH_LIST+=("${MODULE_RELATIVE_PATH_STRING}")
done <<<"${SELECTED_MODULE_LIST_STRING}"

if [[ 0 -eq "${#MODULE_RELATIVE_PATH_LIST[@]}" ]]; then
    fail "no published module found to compare — an empty module list here would report a pass over nothing"
fi

DECLARATION_OUTPUT_STRING="$(read_module_path_list "${MODULE_RELATIVE_PATH_LIST[@]}")"

UNREADABLE_LINE_LIST_STRING="$(printf '%s\n' "${DECLARATION_OUTPUT_STRING}" | grep $'\tUNREADABLE\t' || true)"
if [[ "" != "${UNREADABLE_LINE_LIST_STRING}" ]]; then
    printf '%s\n' "${UNREADABLE_LINE_LIST_STRING}" | cut -f1,3- | sed 's/^/    /'
    fail "the toolchain could not read the module declaration of the module(s) above — the band cannot tell what they publish, and a module whose path it cannot read is not a module that passed"
fi

if [[ "gate" = "${MODE_STRING}" ]]; then
    check_contract_completeness "${MODULE_RELATIVE_PATH_LIST[@]}"
fi

COMPARISON_INPUT_LIST=()
SKIPPED_LINE_LIST=()
for MODULE_RELATIVE_PATH_STRING in "${MODULE_RELATIVE_PATH_LIST[@]}"; do
    MODULE_PATH_STRING="$(awk -F'\t' -v module="${MODULE_RELATIVE_PATH_STRING}" '$1 == module && $2 == "MODULE" { print $3; exit }' <<<"${DECLARATION_OUTPUT_STRING}")"
    if [[ "" = "${MODULE_PATH_STRING}" ]]; then
        fail "${MODULE_RELATIVE_PATH_STRING} produced no module path — the declaration reader did not account for every module"
    fi
    LATEST_TAG_STRING="$(get_latest_tag "${MODULE_PATH_STRING}")"
    if [[ "" = "${LATEST_TAG_STRING}" ]]; then
        SKIPPED_LINE_LIST+=("${MODULE_RELATIVE_PATH_STRING}: ${MODULE_PATH_STRING} carries no tag, so it has no published surface to compare against")
        continue
    fi
    VERSION_STRING="${LATEST_TAG_STRING##*/}"
    COMPARISON_INPUT_LIST+=("${MODULE_RELATIVE_PATH_STRING}"$'\t'"${MODULE_PATH_STRING}"$'\t'"${MODULE_PATH_STRING}@${VERSION_STRING}")
done

if [[ "" = "$(released_melody_module_path_list "${REPOSITORY_ROOT_DIRECTORY_STRING}")" ]]; then
    fail "no released melody module was read from the tags — every module would read as untagged, and a pass over nothing is not a pass"
fi

if [[ 0 -eq "${#COMPARISON_INPUT_LIST[@]}" && "" = "${REQUESTED_MODULE_LIST_STRING}" ]]; then
    fail "none of the ${#MODULE_RELATIVE_PATH_LIST[@]} discovered module(s) carries a tag — nothing to compare, and a pass over nothing is not a pass"
fi

COMPARISON_OUTPUT_STRING=""
if [[ 0 -lt "${#COMPARISON_INPUT_LIST[@]}" ]]; then
    COMPARISON_OUTPUT_STRING="$(run_comparisons "${COMPARISON_INPUT_LIST[@]}")"
    verify_protocol "${COMPARISON_OUTPUT_STRING}" "${#COMPARISON_INPUT_LIST[@]}"
fi

MEASURED_FACT_LIST_STRING="$(read_measured_fact_list "${COMPARISON_OUTPUT_STRING}")"

TILDE_FACT_LIST_STRING="$(printf '%s\n' "${MEASURED_FACT_LIST_STRING}" | grep '~' || true)"
if [[ "" != "${TILDE_FACT_LIST_STRING}" ]]; then
    printf '%s\n' "${TILDE_FACT_LIST_STRING}" | sed 's/^/    /'
    fail "the fact(s) above carry a '~', which is the baseline's field separator — they cannot be filed as they are, and the reader has to learn an escape before the run can pass"
fi

if [[ "report" = "${MODE_STRING}" ]]; then
    if [[ "" = "${MEASURED_FACT_LIST_STRING}" ]]; then
        info "no published module differs from its last tag — no baseline row is needed"
        exit 0
    fi
    printf '%s\n' "${MEASURED_FACT_LIST_STRING}" | awk -F'\t' 'NF >= 4 { print $1 " ~ " $2 " ~ " $3 " ~ " $4 " ~ unclassified ~ " }'
    exit 0
fi

MEASURED_COUNT_NUMBER="$(printf '%s\n' "${MEASURED_FACT_LIST_STRING}" | grep -c . || true)"

info "${#MODULE_RELATIVE_PATH_LIST[@]} of $(grep -c . <<<"${DISCOVERED_MODULE_LIST_STRING}") discovered published module(s) run: ${#COMPARISON_INPUT_LIST[@]} compared with their last tag, ${#SKIPPED_LINE_LIST[@]} skipped, ${MEASURED_COUNT_NUMBER} difference(s) measured, ${#BASELINE_KEY_LIST[@]} baseline row(s)"

for SKIPPED_LINE_STRING in "${SKIPPED_LINE_LIST[@]}"; do
    info "skipped ${SKIPPED_LINE_STRING}"
done

if [[ $((${#COMPARISON_INPUT_LIST[@]} + ${#SKIPPED_LINE_LIST[@]})) -ne "${#MODULE_RELATIVE_PATH_LIST[@]}" ]]; then
    fail "compared ${#COMPARISON_INPUT_LIST[@]} + skipped ${#SKIPPED_LINE_LIST[@]} does not equal the ${#MODULE_RELATIVE_PATH_LIST[@]} modules run — the run did not account for every module"
fi

FAILED_BOOLEAN="false"
MATCHED_INDEX_LIST_STRING=""
DECIDED_ROW_LIST_STRING=""

while IFS=$'\t' read -r FACT_MODULE_STRING FACT_CLASS_STRING FACT_OBJECT_STRING FACT_CHANGE_STRING; do
    if [[ "" = "${FACT_MODULE_STRING}" ]]; then
        continue
    fi

    FACT_KEY_STRING="${FACT_MODULE_STRING}"$'\t'"${FACT_OBJECT_STRING}"
    BASELINE_INDEX_NUMBER=-1
    for INDEX_NUMBER in "${!BASELINE_KEY_LIST[@]}"; do
        if [[ "${BASELINE_KEY_LIST[${INDEX_NUMBER}]}" = "${FACT_KEY_STRING}" ]]; then
            BASELINE_INDEX_NUMBER="${INDEX_NUMBER}"
            break
        fi
    done

    if [[ -1 -eq "${BASELINE_INDEX_NUMBER}" ]]; then
        FAILED_BOOLEAN="true"
        println "unfiled: ${FACT_MODULE_STRING} ($(get_old_spec_of_module "${FACT_MODULE_STRING}")) ${FACT_CLASS_STRING} ${FACT_OBJECT_STRING}: ${FACT_CHANGE_STRING}"
        continue
    fi

    MATCHED_INDEX_LIST_STRING="${MATCHED_INDEX_LIST_STRING}${BASELINE_INDEX_NUMBER}"$'\n'

    if [[ "${BASELINE_CLASS_LIST[${BASELINE_INDEX_NUMBER}]}" != "${FACT_CLASS_STRING}" ]]; then
        FAILED_BOOLEAN="true"
        println "class changed: ${FACT_MODULE_STRING} ${FACT_OBJECT_STRING} is filed as ${BASELINE_CLASS_LIST[${BASELINE_INDEX_NUMBER}]} and measures ${FACT_CLASS_STRING} — an addition that became a break, or a break that became an addition, is a different decision, and the row has to be re-decided"
        continue
    fi

    if [[ "${BASELINE_CHANGE_LIST[${BASELINE_INDEX_NUMBER}]}" != "${FACT_CHANGE_STRING}" ]]; then
        FAILED_BOOLEAN="true"
        println "change text changed: ${FACT_MODULE_STRING} ${FACT_OBJECT_STRING} is filed as '${BASELINE_CHANGE_LIST[${BASELINE_INDEX_NUMBER}]}' and measures '${FACT_CHANGE_STRING}' — the row describes a different change than the one that occurs, so it has to be rewritten"
        continue
    fi

    DECIDED_ROW_LIST_STRING="${DECIDED_ROW_LIST_STRING}${FACT_MODULE_STRING}"$'\t'"${FACT_CLASS_STRING}"$'\t'"${BASELINE_DISPOSITION_LIST[${BASELINE_INDEX_NUMBER}]}"$'\t'"${FACT_OBJECT_STRING}"$'\t'"${FACT_CHANGE_STRING}"$'\n'
done <<<"${MEASURED_FACT_LIST_STRING}"

for INDEX_NUMBER in "${!BASELINE_KEY_LIST[@]}"; do
    if grep -qx "${INDEX_NUMBER}" <<<"${MATCHED_INDEX_LIST_STRING}"; then
        continue
    fi

    if ! grep -Fxq -- "${BASELINE_MODULE_LIST[${INDEX_NUMBER}]}" <<<"${DISCOVERED_MODULE_LIST_STRING}"; then
        FAILED_BOOLEAN="true"
        println "stale baseline row: ${BASELINE_MODULE_LIST[${INDEX_NUMBER}]} is no longer a published module in this tree — the row names something the run cannot measure, so it has to go"
        continue
    fi

    if ! grep -Fxq -- "${BASELINE_MODULE_LIST[${INDEX_NUMBER}]}" <<<"${SELECTED_MODULE_LIST_STRING}"; then
        continue
    fi

    FAILED_BOOLEAN="true"
    STALE_OBJECT_STRING="$(printf '%s' "${BASELINE_KEY_LIST[${INDEX_NUMBER}]}" | cut -f2)"
    println "stale baseline row: ${BASELINE_MODULE_LIST[${INDEX_NUMBER}]} ${STALE_OBJECT_STRING} no longer differs from the last tag — the change it files is gone, or a release moved the tag past it, so the row has to go"
done

CLASSIFICATION_LIST_STRING=""
CONTRACT_DECIDED_ROW_LIST_STRING="$(printf '%s' "${DECIDED_ROW_LIST_STRING}" | awk -F'\t' '$1 == "v4" || $1 ~ /^integrations\/.+\/v4$/')"
if [[ "" != "${CONTRACT_DECIDED_ROW_LIST_STRING}" ]]; then
    CLASSIFICATION_LIST_STRING="$(classify_contract_row_list "${CONTRACT_DECIDED_ROW_LIST_STRING}" "$(read_valid_contract_row_list "${CONTRACT_FILE_PATH}" "${CONTRACT_FILE_RELATIVE_PATH}")" "${CONTRACT_FILE_RELATIVE_PATH}" "${CONTRACT_INTERFACE_OUTPUT_STRING}")"
    if awk -F'\t' '$1 == "REFUSED" { found = 1 } END { exit !found }' <<<"${CLASSIFICATION_LIST_STRING}"; then
        FAILED_BOOLEAN="true"
        awk -F'\t' '$1 == "REFUSED" { print "refused: " $2 " " $3 ": " $4 " — " $5 }' <<<"${CLASSIFICATION_LIST_STRING}"
    fi
fi

if [[ "true" = "${FAILED_BOOLEAN}" ]]; then
    fail "the differences from the last tags and the baseline disagree — file each new difference with its class and a disposition, re-decide every row whose class or change moved or whose interface class refuses it, and delete every stale row"
fi

print_rows_of() {
    local CLASS_STRING="${1:?}"
    local DISPOSITION_STRING="${2:?}"
    local HEADING_STRING="${3:?}"

    local ROW_LIST_STRING
    ROW_LIST_STRING="$(printf '%s' "${DECIDED_ROW_LIST_STRING}" | awk -F'\t' -v class="${CLASS_STRING}" -v disposition="${DISPOSITION_STRING}" '$2 == class && $3 == disposition { print $1 "\t" $4 "\t" $5 }')"
    if [[ "" = "${ROW_LIST_STRING}" ]]; then
        return 0
    fi

    println ""
    println "${HEADING_STRING} — $(printf '%s\n' "${ROW_LIST_STRING}" | grep -c .) row(s)"
    printf '%s\n' "${ROW_LIST_STRING}" | cut -f1 | sort | uniq -c | awk '{ print $2 "\t" $1 }' |
        while IFS=$'\t' read -r MODULE_NAME_STRING MODULE_COUNT_STRING; do
            println "    ${MODULE_NAME_STRING} ($(get_old_spec_of_module "${MODULE_NAME_STRING}")): ${MODULE_COUNT_STRING}"
        done
}

print_rows_of "incompatible" "unclassified" "INCOMPATIBLE, UNDECIDED — each of these needs a keep or a cut before the next tag"
print_rows_of "incompatible" "cut" "incompatible, decided to leave this major before the tag"
print_rows_of "incompatible" "keep" "incompatible, decided to ship on this major as a documented break"
print_rows_of "compatible" "unclassified" "compatible additions, undecided"
print_rows_of "compatible" "cut" "compatible additions, decided to leave this major"
print_rows_of "compatible" "keep" "compatible additions, decided to ship"
report_contract_classification "${CLASSIFICATION_LIST_STRING}"

UNDECIDED_COUNT_NUMBER="$(printf '%s' "${DECIDED_ROW_LIST_STRING}" | awk -F'\t' '$3 == "unclassified"' | grep -c . || true)"
println ""
success "every difference between a published module and its last tag is filed with its class and a disposition, and every baseline row still occurs — ${UNDECIDED_COUNT_NUMBER} of ${MEASURED_COUNT_NUMBER} still undecided"
