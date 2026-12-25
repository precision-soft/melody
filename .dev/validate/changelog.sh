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

BASELINE_PATH_STRING=".dev/validate/changelog.baseline"

GATED_SCOPE_STRING_LIST=(
    "v1"
    "v2"
    "v1+v2"
    "v3"
)

SECTION_ORDER_STRING_LIST=(
    "Breaking Changes"
    "Added"
    "Changed"
    "Deprecated"
    "Removed"
    "Fixed"
    "Security"
    "Documentation"
)

REPORT_BOOLEAN="false"

while [[ 0 -lt $# ]]; do
    if [[ "-h" = "${1}" ]]; then
        println "usage: changelog.sh [-h] [--report]"
        println ""
        println "  -h        show this help and exit"
        println "  --report  print the findings without a verdict"
        exit 0
    elif [[ "--report" = "${1}" ]]; then
        REPORT_BOOLEAN="true"
        shift
    else
        fail "unknown flag: ${1}"
    fi
done

TEMPORARY_DIRECTORY_STRING="$(mktemp -d)"
trap 'rm -rf "${TEMPORARY_DIRECTORY_STRING}"' EXIT

list_repository_path() {
    git ls-files --cached --others --exclude-standard -- "$@" | sort -u
}

major_of_changelog() {
    local CHANGELOG_PATH_STRING="${1:?}"

    local DIRECTORY_STRING
    DIRECTORY_STRING="$(dirname "${CHANGELOG_PATH_STRING}")"

    while [[ "." != "${DIRECTORY_STRING}" && "/" != "${DIRECTORY_STRING}" ]]; do
        if [[ -f "${DIRECTORY_STRING}/go.mod" ]]; then
            break
        fi

        DIRECTORY_STRING="$(dirname "${DIRECTORY_STRING}")"
    done

    if [[ ! -f "${DIRECTORY_STRING}/go.mod" ]]; then
        printf 'unknown'

        return 0
    fi

    local MODULE_PATH_STRING
    MODULE_PATH_STRING="$(awk '/^module / { print $2; exit }' "${DIRECTORY_STRING}/go.mod")"

    if [[ "${MODULE_PATH_STRING}" =~ /(v[0-9]+)(/|$) ]]; then
        printf '%s' "${BASH_REMATCH[1]}"

        return 0
    fi

    printf 'v1'
}

family_of_changelog() {
    local CHANGELOG_PATH_STRING="${1:?}"

    local DIRECTORY_STRING
    DIRECTORY_STRING="$(dirname "${CHANGELOG_PATH_STRING}")"

    if [[ "${DIRECTORY_STRING}" =~ ^(.*)/v[0-9]+$ ]]; then
        printf '%s' "${BASH_REMATCH[1]}"

        return 0
    fi

    if [[ "${DIRECTORY_STRING}" =~ ^v[0-9]+$ ]]; then
        printf '.'

        return 0
    fi

    if [[ "${DIRECTORY_STRING}" =~ ^v[0-9]+/(.*)$ ]]; then
        printf '%s' "${BASH_REMATCH[1]}"

        return 0
    fi

    printf '%s' "${DIRECTORY_STRING}"
}

CHANGELOG_PATH_STRING_LIST=()
while IFS= read -r CHANGELOG_PATH_STRING; do
    if [[ "" = "${CHANGELOG_PATH_STRING}" ]]; then
        continue
    fi

    CHANGELOG_PATH_STRING_LIST+=("${CHANGELOG_PATH_STRING}")
done < <(list_repository_path '*CHANGELOG.md' 'CHANGELOG.md')

if [[ 0 -eq ${#CHANGELOG_PATH_STRING_LIST[@]} ]]; then
    fail "the reader found no changelog to check, which is the reader being broken rather than the tree being clean — NO VERDICT was produced"
fi

FINDING_PATH_STRING="${TEMPORARY_DIRECTORY_STRING}/finding"
: > "${FINDING_PATH_STRING}"

CROSS_MAJOR_PATH_STRING="${TEMPORARY_DIRECTORY_STRING}/cross-major"
: > "${CROSS_MAJOR_PATH_STRING}"

ENTRY_PATH_STRING="${TEMPORARY_DIRECTORY_STRING}/entry"
: > "${ENTRY_PATH_STRING}"

record_finding() {
    local SCOPE_STRING="${1:?}"
    local DIMENSION_STRING="${2:?}"
    local KEY_STRING="${3:?}"

    printf '%s\t%s\t%s\n' "${SCOPE_STRING}" "${DIMENSION_STRING}" "${KEY_STRING}" >> "${FINDING_PATH_STRING}"
}

is_known_section() {
    local SECTION_STRING="${1:?}"

    local KNOWN_SECTION_STRING
    for KNOWN_SECTION_STRING in "${SECTION_ORDER_STRING_LIST[@]}"; do
        if [[ "${KNOWN_SECTION_STRING}" = "${SECTION_STRING}" ]]; then
            return 0
        fi
    done

    return 1
}

section_rank_of() {
    local SECTION_STRING="${1:?}"

    local RANK_INTEGER=0
    local KNOWN_SECTION_STRING
    for KNOWN_SECTION_STRING in "${SECTION_ORDER_STRING_LIST[@]}"; do
        RANK_INTEGER=$((RANK_INTEGER + 1))

        if [[ "${KNOWN_SECTION_STRING}" = "${SECTION_STRING}" ]]; then
            printf '%s' "${RANK_INTEGER}"

            return 0
        fi
    done

    printf '0'
}

BLOCK_COUNT_INTEGER=0
SECTION_COUNT_INTEGER=0
ENTRY_COUNT_INTEGER=0
CUT_MARKER_COUNT_INTEGER=0
BUILD_VERSION_CHECKED_COUNT_INTEGER=0
BUILD_VERSION_FINDING_COUNT_INTEGER=0

for CHANGELOG_PATH_STRING in "${CHANGELOG_PATH_STRING_LIST[@]}"; do
    MAJOR_STRING="$(major_of_changelog "${CHANGELOG_PATH_STRING}")"
    FAMILY_STRING="$(family_of_changelog "${CHANGELOG_PATH_STRING}")"

    BLOCK_TITLE_STRING=""
    NEWEST_RELEASED_BLOCK_TITLE_STRING=""
    CURRENT_SECTION_STRING=""
    PREVIOUS_SECTION_STRING=""
    declare -A BLOCK_SECTION_LINE_INTEGER_MAP=()
    FILE_ENTRY_COUNT_INTEGER=0

    LINE_NUMBER_INTEGER=0
    while IFS= read -r LINE_STRING || [[ "" != "${LINE_STRING}" ]]; do
        LINE_NUMBER_INTEGER=$((LINE_NUMBER_INTEGER + 1))

        if [[ "${LINE_STRING}" == "## "* ]]; then
            BLOCK_TITLE_STRING="${LINE_STRING#\#\# }"
            CURRENT_SECTION_STRING=""
            PREVIOUS_SECTION_STRING=""
            BLOCK_SECTION_LINE_INTEGER_MAP=()
            BLOCK_COUNT_INTEGER=$((BLOCK_COUNT_INTEGER + 1))

            if [[ "" = "${NEWEST_RELEASED_BLOCK_TITLE_STRING}" && "Unreleased" != "${BLOCK_TITLE_STRING//[\[\]]/}" ]]; then
                NEWEST_RELEASED_BLOCK_TITLE_STRING="${BLOCK_TITLE_STRING}"
            fi

            continue
        fi

        if [[ "${LINE_STRING}" == "### "* ]]; then
            if [[ "" = "${BLOCK_TITLE_STRING}" ]]; then
                record_finding "${MAJOR_STRING}" "orphan" "${CHANGELOG_PATH_STRING}:${LINE_NUMBER_INTEGER} opens a section outside any release block"

                continue
            fi

            CURRENT_SECTION_STRING="${LINE_STRING#\#\#\# }"
            SECTION_COUNT_INTEGER=$((SECTION_COUNT_INTEGER + 1))

            if [[ "" != "${BLOCK_SECTION_LINE_INTEGER_MAP[${CURRENT_SECTION_STRING}]:-}" ]]; then
                record_finding "${MAJOR_STRING}" "duplicate" "${CHANGELOG_PATH_STRING} ${BLOCK_TITLE_STRING}: ### ${CURRENT_SECTION_STRING} is opened again at line ${LINE_NUMBER_INTEGER}, the first at line ${BLOCK_SECTION_LINE_INTEGER_MAP[${CURRENT_SECTION_STRING}]}"
            else
                BLOCK_SECTION_LINE_INTEGER_MAP["${CURRENT_SECTION_STRING}"]="${LINE_NUMBER_INTEGER}"
            fi

            if ! is_known_section "${CURRENT_SECTION_STRING}"; then
                record_finding "${MAJOR_STRING}" "vocabulary" "${CHANGELOG_PATH_STRING} ${BLOCK_TITLE_STRING}: ### ${CURRENT_SECTION_STRING} is not one of the sections this tree writes"

                PREVIOUS_SECTION_STRING=""

                continue
            fi

            if [[ "" != "${PREVIOUS_SECTION_STRING}" ]]; then
                PREVIOUS_RANK_INTEGER="$(section_rank_of "${PREVIOUS_SECTION_STRING}")"
                CURRENT_RANK_INTEGER="$(section_rank_of "${CURRENT_SECTION_STRING}")"

                if [[ ${CURRENT_RANK_INTEGER} -lt ${PREVIOUS_RANK_INTEGER} ]]; then
                    record_finding "${MAJOR_STRING}" "order" "${CHANGELOG_PATH_STRING} ${BLOCK_TITLE_STRING}: ### ${PREVIOUS_SECTION_STRING} stands before ### ${CURRENT_SECTION_STRING}"
                fi
            fi

            PREVIOUS_SECTION_STRING="${CURRENT_SECTION_STRING}"

            continue
        fi

        if [[ "${LINE_STRING}" == "- "* ]]; then
            if [[ "" = "${CURRENT_SECTION_STRING}" ]]; then
                record_finding "${MAJOR_STRING}" "orphan" "${CHANGELOG_PATH_STRING}:${LINE_NUMBER_INTEGER} carries an entry under no section"

                continue
            fi

            FILE_ENTRY_COUNT_INTEGER=$((FILE_ENTRY_COUNT_INTEGER + 1))
            ENTRY_COUNT_INTEGER=$((ENTRY_COUNT_INTEGER + 1))

            if [[ "${LINE_STRING}" == *"C→v4"* ]]; then
                CUT_MARKER_COUNT_INTEGER=$((CUT_MARKER_COUNT_INTEGER + 1))

                if [[ "v3" != "${MAJOR_STRING}" ]]; then
                    record_finding "${MAJOR_STRING}" "cut-marker" "${CHANGELOG_PATH_STRING}:${LINE_NUMBER_INTEGER} marks an entry C→v4 on a changelog of ${MAJOR_STRING}, and the marker describes the cut from v3 to v4"
                fi

                if [[ "Unreleased" != "${BLOCK_TITLE_STRING//[\[\]]/}" ]]; then
                    record_finding "${MAJOR_STRING}" "cut-marker" "${CHANGELOG_PATH_STRING}:${LINE_NUMBER_INTEGER} marks an entry C→v4 inside the released block ${BLOCK_TITLE_STRING}, and a released entry has no change left to move"
                fi
            fi

            if [[ ("Unreleased" = "${BLOCK_TITLE_STRING//[\[\]]/}" || "${NEWEST_RELEASED_BLOCK_TITLE_STRING}" = "${BLOCK_TITLE_STRING}") && ("v1" = "${MAJOR_STRING}" || "v2" = "${MAJOR_STRING}") ]]; then
                printf '%s\t%s\t%s\t%s\n' "${MAJOR_STRING}" "${CURRENT_SECTION_STRING}" "${FAMILY_STRING}" "${LINE_STRING#- }" >> "${ENTRY_PATH_STRING}"
            fi
        fi
    done < "${CHANGELOG_PATH_STRING}"

    ALIEN_BULLET_COUNT_INTEGER="$(grep -c '^[*+] ' "${CHANGELOG_PATH_STRING}" || true)"

    if [[ 0 -lt ${ALIEN_BULLET_COUNT_INTEGER} ]]; then
        fail "${CHANGELOG_PATH_STRING} writes ${ALIEN_BULLET_COUNT_INTEGER} entr(ies) with a bullet this reader does not know, so what it did read is a subset of the file — NO VERDICT was produced"
    fi

    if [[ 0 -eq ${FILE_ENTRY_COUNT_INTEGER} ]]; then
        fail "the reader took no entry out of ${CHANGELOG_PATH_STRING}, and a changelog with nothing in it is the reader being broken rather than the file being empty — NO VERDICT was produced"
    fi

    VERSION_SOURCE_PATH_STRING="$(dirname "${CHANGELOG_PATH_STRING}")/version/version.go"

    if [[ -f "${VERSION_SOURCE_PATH_STRING}" && "" != "${NEWEST_RELEASED_BLOCK_TITLE_STRING}" ]]; then
        BUILD_VERSION_STRING="$(sed -n 's/^var buildVersion = "\(.*\)"$/\1/p' "${VERSION_SOURCE_PATH_STRING}")"

        if [[ "" = "${BUILD_VERSION_STRING}" ]]; then
            fail "the reader found no buildVersion in ${VERSION_SOURCE_PATH_STRING} — NO VERDICT was produced"
        fi

        if [[ ! "${NEWEST_RELEASED_BLOCK_TITLE_STRING}" =~ ^\[(v[^]]+)\] ]]; then
            fail "the reader found no version in the block ${NEWEST_RELEASED_BLOCK_TITLE_STRING} of ${CHANGELOG_PATH_STRING} — NO VERDICT was produced"
        fi

        BUILD_VERSION_CHECKED_COUNT_INTEGER=$((BUILD_VERSION_CHECKED_COUNT_INTEGER + 1))

        if [[ "${BASH_REMATCH[1]}" != "${BUILD_VERSION_STRING}" ]]; then
            println "  build-version  ${VERSION_SOURCE_PATH_STRING} says ${BUILD_VERSION_STRING} and the newest release of ${CHANGELOG_PATH_STRING} is ${BASH_REMATCH[1]}"
            BUILD_VERSION_FINDING_COUNT_INTEGER=$((BUILD_VERSION_FINDING_COUNT_INTEGER + 1))
        fi
    fi
done

if [[ 0 -eq ${BUILD_VERSION_CHECKED_COUNT_INTEGER} ]]; then
    fail "the reader compared no buildVersion with a changelog, which is the pairing being broken rather than the tree being clean — NO VERDICT was produced"
fi

CROSS_MAJOR_COUNT_INTEGER=0
COMMON_ENTRY_COUNT_INTEGER=0

if [[ -s "${ENTRY_PATH_STRING}" ]]; then
    awk -F'\t' '
        {
            key = $3 "\x01" $4

            if ("v1" == $1) {
                if (key in firstSection) {
                    next
                }

                firstSection[key] = $2

                next
            }

            secondSection[key] = $2
        }
        END {
            for (key in secondSection) {
                if (!(key in firstSection)) {
                    continue
                }

                printf "%s\n", "common"

                if (firstSection[key] != secondSection[key]) {
                    split(key, part, "\x01")
                    printf "%s\t%s\t%s\t%s\n", firstSection[key], secondSection[key], part[1], substr(part[2], 1, 110) > "/dev/stderr"
                }
            }
        }
    ' "${ENTRY_PATH_STRING}" > "${TEMPORARY_DIRECTORY_STRING}/common" 2> "${CROSS_MAJOR_PATH_STRING}"

    COMMON_ENTRY_COUNT_INTEGER="$(wc -l < "${TEMPORARY_DIRECTORY_STRING}/common")"

    while IFS=$'\t' read -r FIRST_SECTION_STRING SECOND_SECTION_STRING FAMILY_STRING ENTRY_TEXT_STRING; do
        if [[ "" = "${FIRST_SECTION_STRING}" ]]; then
            continue
        fi

        println "  cross-major  ${FAMILY_STRING}: v1 files it under ### ${FIRST_SECTION_STRING} and v2 under ### ${SECOND_SECTION_STRING}: ${ENTRY_TEXT_STRING}"
        CROSS_MAJOR_COUNT_INTEGER=$((CROSS_MAJOR_COUNT_INTEGER + 1))
    done < "${CROSS_MAJOR_PATH_STRING}"
fi

if [[ 0 -eq ${COMMON_ENTRY_COUNT_INTEGER} ]]; then
    fail "the reader paired no entry between v1 and v2, which is the pairing being broken rather than the two majors having nothing in common — NO VERDICT was produced"
fi

if [[ 0 -eq ${BLOCK_COUNT_INTEGER} || 0 -eq ${SECTION_COUNT_INTEGER} || 0 -eq ${ENTRY_COUNT_INTEGER} ]]; then
    fail "the reader found no block, section or entry to check, which is the reader being broken rather than the tree being clean — NO VERDICT was produced"
fi

info "${#CHANGELOG_PATH_STRING_LIST[@]} changelog(s): ${BLOCK_COUNT_INTEGER} block(s), ${SECTION_COUNT_INTEGER} section(s), ${ENTRY_COUNT_INTEGER} entr(ies); ${COMMON_ENTRY_COUNT_INTEGER} entr(ies) common to v1 and v2; ${CUT_MARKER_COUNT_INTEGER} entr(ies) marked C→v4"

FINDING_COUNT_INTEGER="$(wc -l < "${FINDING_PATH_STRING}")"

if [[ "true" = "${REPORT_BOOLEAN}" ]]; then
    while IFS=$'\t' read -r FINDING_SCOPE_STRING FINDING_DIMENSION_STRING FINDING_KEY_STRING; do
        if [[ "" = "${FINDING_SCOPE_STRING}" ]]; then
            continue
        fi

        println "  finding  ${FINDING_DIMENSION_STRING}  ${FINDING_SCOPE_STRING}: ${FINDING_KEY_STRING}"
    done < <(sort "${FINDING_PATH_STRING}")

    warning "report only: ${FINDING_COUNT_INTEGER} finding(s) and ${CROSS_MAJOR_COUNT_INTEGER} cross-major finding(s) printed and NO VERDICT was produced"

    exit 0
fi

if [[ ! -f "${BASELINE_PATH_STRING}" ]]; then
    fail "the baseline is missing: ${BASELINE_PATH_STRING}. Without it every recorded block reads as new, so restore it rather than let the run invent a verdict"
fi

trim_field() {
    local VALUE_STRING="${1-}"

    VALUE_STRING="${VALUE_STRING#"${VALUE_STRING%%[![:space:]]*}"}"
    VALUE_STRING="${VALUE_STRING%"${VALUE_STRING##*[![:space:]]}"}"

    printf '%s' "${VALUE_STRING}"
}

declare -A BASELINE_LINE_INTEGER_MAP=()
declare -A BASELINE_REASON_STRING_MAP=()
declare -A BASELINE_CONSUMED_INTEGER_MAP=()

BASELINE_LINE_NUMBER_INTEGER=0
BROKEN_COUNT_INTEGER=0

while IFS= read -r BASELINE_LINE_STRING || [[ "" != "${BASELINE_LINE_STRING}" ]]; do
    BASELINE_LINE_NUMBER_INTEGER=$((BASELINE_LINE_NUMBER_INTEGER + 1))

    if [[ "" = "${BASELINE_LINE_STRING// /}" ]]; then
        continue
    fi

    case "${BASELINE_LINE_STRING}" in \#*) continue ;; esac

    IFS='~' read -r ROW_SCOPE_STRING ROW_DIMENSION_STRING ROW_KEY_STRING ROW_REASON_STRING <<< "${BASELINE_LINE_STRING}"

    ROW_SCOPE_STRING="$(trim_field "${ROW_SCOPE_STRING}")"
    ROW_DIMENSION_STRING="$(trim_field "${ROW_DIMENSION_STRING}")"
    ROW_KEY_STRING="$(trim_field "${ROW_KEY_STRING}")"
    ROW_REASON_STRING="$(trim_field "${ROW_REASON_STRING}")"

    if [[ "" = "${ROW_SCOPE_STRING}" || "" = "${ROW_DIMENSION_STRING}" || "" = "${ROW_KEY_STRING}" || "" = "${ROW_REASON_STRING}" ]]; then
        println "  broken   ${BASELINE_PATH_STRING}:${BASELINE_LINE_NUMBER_INTEGER} does not split into scope ~ dimension ~ key ~ reason"
        BROKEN_COUNT_INTEGER=$((BROKEN_COUNT_INTEGER + 1))
        continue
    fi

    if [[ "cross-major" = "${ROW_DIMENSION_STRING}" ]]; then
        println "  broken   ${BASELINE_PATH_STRING}:${BASELINE_LINE_NUMBER_INTEGER} excuses a cross-major finding, which is the one thing this list may not hold: the same sentence cannot belong under two sections on two majors that ship the same framework"
        BROKEN_COUNT_INTEGER=$((BROKEN_COUNT_INTEGER + 1))
        continue
    fi

    if [[ "${ROW_KEY_STRING}" == *"*"* ]]; then
        println "  broken   ${BASELINE_PATH_STRING}:${BASELINE_LINE_NUMBER_INTEGER} carries a wildcard, which would silently grow to cover the next block: write one line per fact"
        BROKEN_COUNT_INTEGER=$((BROKEN_COUNT_INTEGER + 1))
        continue
    fi

    BASELINE_KEY_STRING="${ROW_SCOPE_STRING}"$'\t'"${ROW_DIMENSION_STRING}"$'\t'"${ROW_KEY_STRING}"

    if [[ "" != "${BASELINE_LINE_INTEGER_MAP[${BASELINE_KEY_STRING}]:-}" ]]; then
        println "  broken   ${BASELINE_PATH_STRING}:${BASELINE_LINE_NUMBER_INTEGER} repeats the entry first written at line ${BASELINE_LINE_INTEGER_MAP[${BASELINE_KEY_STRING}]}"
        BROKEN_COUNT_INTEGER=$((BROKEN_COUNT_INTEGER + 1))
        continue
    fi

    BASELINE_LINE_INTEGER_MAP["${BASELINE_KEY_STRING}"]="${BASELINE_LINE_NUMBER_INTEGER}"
    BASELINE_REASON_STRING_MAP["${BASELINE_KEY_STRING}"]="${ROW_REASON_STRING}"
    BASELINE_CONSUMED_INTEGER_MAP["${BASELINE_KEY_STRING}"]=0
done < "${BASELINE_PATH_STRING}"

UNRECORDED_COUNT_INTEGER=0
RECORDED_COUNT_INTEGER=0
UNGATED_COUNT_INTEGER=0

is_gated_scope() {
    local SCOPE_STRING="${1:?}"

    local GATED_SCOPE_STRING
    for GATED_SCOPE_STRING in "${GATED_SCOPE_STRING_LIST[@]}"; do
        if [[ "${GATED_SCOPE_STRING}" = "${SCOPE_STRING}" ]]; then
            return 0
        fi
    done

    return 1
}

while IFS= read -r FINDING_LINE_STRING; do
    if [[ "" = "${FINDING_LINE_STRING}" ]]; then
        continue
    fi

    FINDING_SCOPE_STRING="${FINDING_LINE_STRING%%$'\t'*}"

    if [[ "" != "${BASELINE_LINE_INTEGER_MAP[${FINDING_LINE_STRING}]:-}" ]]; then
        BASELINE_CONSUMED_INTEGER_MAP["${FINDING_LINE_STRING}"]=$((BASELINE_CONSUMED_INTEGER_MAP[${FINDING_LINE_STRING}] + 1))
        RECORDED_COUNT_INTEGER=$((RECORDED_COUNT_INTEGER + 1))
        continue
    fi

    FINDING_REMAINDER_STRING="${FINDING_LINE_STRING#*$'\t'}"
    FINDING_DIMENSION_STRING="${FINDING_REMAINDER_STRING%%$'\t'*}"
    FINDING_KEY_STRING="${FINDING_REMAINDER_STRING#*$'\t'}"

    if ! is_gated_scope "${FINDING_SCOPE_STRING}"; then
        UNGATED_COUNT_INTEGER=$((UNGATED_COUNT_INTEGER + 1))
        continue
    fi

    println "  unrecorded ${FINDING_DIMENSION_STRING}  ${FINDING_SCOPE_STRING}: ${FINDING_KEY_STRING}"
    UNRECORDED_COUNT_INTEGER=$((UNRECORDED_COUNT_INTEGER + 1))
done < <(sort -u "${FINDING_PATH_STRING}")

STALE_COUNT_INTEGER=0
for BASELINE_KEY_STRING in "${!BASELINE_CONSUMED_INTEGER_MAP[@]}"; do
    if [[ 0 -eq ${BASELINE_CONSUMED_INTEGER_MAP[${BASELINE_KEY_STRING}]} ]]; then
        println "  stale    ${BASELINE_PATH_STRING}:${BASELINE_LINE_INTEGER_MAP[${BASELINE_KEY_STRING}]} excuses a block that no longer needs excusing — delete the line (${BASELINE_REASON_STRING_MAP[${BASELINE_KEY_STRING}]})"
        STALE_COUNT_INTEGER=$((STALE_COUNT_INTEGER + 1))
    fi
done

info "${FINDING_COUNT_INTEGER} finding(s): ${RECORDED_COUNT_INTEGER} recorded in the baseline, ${UNRECORDED_COUNT_INTEGER} not, ${UNGATED_COUNT_INTEGER} on a major this band does not gate"

if [[ 0 -lt ${BROKEN_COUNT_INTEGER} ]]; then
    fail "${BROKEN_COUNT_INTEGER} baseline row(s) cannot be read, so the run abandons rather than conclude anything from a list it does not understand"
fi

if [[ 0 -lt ${CROSS_MAJOR_COUNT_INTEGER} ]]; then
    fail "${CROSS_MAJOR_COUNT_INTEGER} entr(ies) common to v1 and v2 are filed under different sections, which no baseline row may excuse"
fi

if [[ 0 -lt ${BUILD_VERSION_FINDING_COUNT_INTEGER} ]]; then
    fail "${BUILD_VERSION_FINDING_COUNT_INTEGER} buildVersion value(s) differ from the newest release of their changelog, which no baseline row may excuse"
fi

if [[ 0 -lt ${UNRECORDED_COUNT_INTEGER} || 0 -lt ${STALE_COUNT_INTEGER} ]]; then
    fail "${UNRECORDED_COUNT_INTEGER} unrecorded finding(s) and ${STALE_COUNT_INTEGER} stale baseline entr(ies)"
fi

success "every changelog block opens each of its sections once, in the declared order, the two published majors file every shared entry alike, and every buildVersion is its newest release"
