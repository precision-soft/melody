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

list_repository_path() {
    comm -23 \
        <(git ls-files --cached --others --exclude-standard -- "$@" | sort -u) \
        <(git ls-files --deleted -- "$@" | sort -u)
}

UNREADABLE_PATH_STRING_LIST=()
while IFS= read -r LISTED_PATH_STRING; do
    if [[ ! -f "${LISTED_PATH_STRING}" || ! -r "${LISTED_PATH_STRING}" ]]; then
        UNREADABLE_PATH_STRING_LIST+=("${LISTED_PATH_STRING}")
    fi
done < <(list_repository_path '*.go' '*.md' '*go.mod')

if [[ 0 -lt ${#UNREADABLE_PATH_STRING_LIST[@]} ]]; then
    fail "the corpus lists ${#UNREADABLE_PATH_STRING_LIST[@]} file(s) the band cannot read: $(printf '%s ' "${UNREADABLE_PATH_STRING_LIST[@]}")"
fi

MAJOR_DIRECTORY_STRING_LIST=(
    "."
    "v2"
    "v3"
    "v4"
)

DEMANDING_MAJOR_DIRECTORY_STRING_LIST=(
    "."
    "v2"
    "v3"
)

UNDOCUMENTED_MODE_INTEGER=0
FILTER_STRING=""

for ARGUMENT_STRING in "$@"; do
    case "${ARGUMENT_STRING}" in
        --undocumented)
            UNDOCUMENTED_MODE_INTEGER=1
            ;;
        --*)
            fail "unknown option ${ARGUMENT_STRING}"
            ;;
        *)
            FILTER_STRING="${ARGUMENT_STRING}"
            ;;
    esac
done

if [[ "" != "${FILTER_STRING}" && 0 -eq ${UNDOCUMENTED_MODE_INTEGER} ]]; then
    fail "a filter is only read by --undocumented"
fi

extract_documented_entry_list() {
    local DOCUMENT_PATH_STRING="${1:?}"
    local LINK_MODE_STRING="${2:-major}"

    awk -v linkMode="${LINK_MODE_STRING}" \
        -v documentDirectory="$(dirname "${DOCUMENT_PATH_STRING}")" '
        function normalizePath(base, target,   segmentList, segmentCount, piece, keptCount, walk, result) {
            segmentCount = split(base "/" target, piece, "/")
            keptCount = 0

            for (walk = 1; walk <= segmentCount; walk++) {
                if ("" == piece[walk] || "." == piece[walk]) {
                    continue
                }

                if (".." == piece[walk]) {
                    if (0 < keptCount) {
                        keptCount--
                    }

                    continue
                }

                segmentList[++keptCount] = piece[walk]
            }

            result = ""
            for (walk = 1; walk <= keptCount; walk++) {
                result = result (1 == walk ? "" : "/") segmentList[walk]
            }

            return result
        }

        function targetOf(rawTarget) {
            if ("relative" == linkMode) {
                return normalizePath(documentDirectory, rawTarget)
            }

            return substr(rawTarget, 7)
        }

        function symbolOf(token,   candidate) {
            candidate = token

            sub(/^(type|func|const|var) /, "", candidate)

            sub(/^\(\*?[A-Za-z][A-Za-z0-9_]*\)\./, "", candidate)
            sub(/^[a-z][a-z0-9]*\./, "", candidate)

            if ("relative" == linkMode) {
                sub(/^[A-Z][A-Za-z0-9_]*\./, "", candidate)
            }

            if (0 == match(candidate, /^[A-Z][A-Za-z0-9_]*/)) {
                return ""
            }

            return substr(candidate, 1, RLENGTH)
        }

        function packageOf(target,   directory) {
            if (target !~ /\.go$/) {
                return target
            }

            if (0 == match(target, /^.*\//)) {
                return ""
            }

            directory = substr(target, 1, RLENGTH - 1)

            return directory
        }

        function matchLink(text) {
            if ("relative" == linkMode) {
                return match(text, /\]\(\.\.?\/[^)]*\)/)
            }

            return match(text, /\]\(\.\.\/\.\.\/[^)]*\)/)
        }

        function scanLinkedSymbol(text,   rest, closeStart, closeLength, head, target, packageDirectory,
                                  headPackageDirectory, openAt, bracketDepthInteger, position, character,
                                  linkText, tokenStart, tokenLength, token, symbol) {
            headPackageDirectory = ""
            rest = text

            while (0 != matchLink(rest)) {
                closeStart = RSTART
                closeLength = RLENGTH
                head = substr(rest, 1, closeStart - 1)
                target = targetOf(substr(rest, closeStart + 2, closeLength - 3))
                rest = substr(rest, closeStart + closeLength)

                openAt = 0
                bracketDepthInteger = 0
                for (position = length(head); 1 <= position; position--) {
                    character = substr(head, position, 1)

                    if ("]" == character) {
                        bracketDepthInteger = bracketDepthInteger + 1
                    } else if ("[" == character) {
                        if (0 == bracketDepthInteger) {
                            openAt = position

                            break
                        }

                        bracketDepthInteger = bracketDepthInteger - 1
                    }
                }

                packageDirectory = packageOf(target)
                if ("" == headPackageDirectory) {
                    headPackageDirectory = packageDirectory
                }

                if (0 == openAt) {
                    continue
                }

                linkText = substr(head, openAt + 1)

                while (0 != match(linkText, /`[^`]+`/)) {
                    tokenStart = RSTART
                    tokenLength = RLENGTH
                    token = substr(linkText, tokenStart + 1, tokenLength - 2)
                    linkText = substr(linkText, tokenStart + tokenLength)

                    symbol = symbolOf(token)
                    if ("" != symbol) {
                        print symbol "\t" packageDirectory
                    }
                }
            }

            return headPackageDirectory
        }

        "relative" == linkMode && $0 !~ /^[ \t]*[-*] / {
            scanLinkedSymbol($0)
        }

        "relative" != linkMode && 1 == inEntry && $0 ~ /^[ \t]+[^ \t]/ && $0 !~ /^[ \t]*[-*] / {
            continuationPackageDirectory = scanLinkedSymbol($0)
            if ("" == entryPackageDirectory) {
                entryPackageDirectory = continuationPackageDirectory
            }

            if (1 == entryTokens) {
                rest = $0

                while (0 != match(rest, /`[^`]+`/)) {
                    token = substr(rest, RSTART + 1, RLENGTH - 2)
                    rest = substr(rest, RSTART + RLENGTH)

                    symbol = symbolOf(token)
                    if ("" != symbol) {
                        print symbol "\t" entryPackageDirectory
                    }
                }
            }

            next
        }

        $0 !~ /^[ \t]*[-*] / {
            inEntry = 0
        }

        /^[ \t]*[-*] / {
            entry = $0
            sub(/^[ \t]*[-*] /, "", entry)

            headPackageDirectory = scanLinkedSymbol(entry)
            inEntry = 1
            entryTokens = 0
            entryPackageDirectory = headPackageDirectory

            if ("relative" == linkMode) {
                next
            }

            if (1 == match(entry, /^`/)) {
                entry = substr(entry, 2)
            } else if (1 == match(entry, /^\*\*/)) {
                entry = substr(entry, 3)
            } else {
                next
            }

            entryTokens = 1

            symbol = symbolOf(entry)
            if ("" != symbol) {
                print symbol "\t" headPackageDirectory
            }

            rest = entry

            while (0 != match(rest, /`[^`]+`/)) {
                tokenStart = RSTART
                tokenLength = RLENGTH
                token = substr(rest, tokenStart + 1, tokenLength - 2)
                rest = substr(rest, tokenStart + tokenLength)

                symbol = symbolOf(token)
                if ("" != symbol) {
                    print symbol "\t" headPackageDirectory
                }
            }
        }
    ' "${DOCUMENT_PATH_STRING}" 2>/dev/null || true
}

list_major_documented_symbol_inventory() {
    local MAJOR_DIRECTORY_STRING="${1:?}"

    local DOCUMENT_PATH_STRING
    for DOCUMENT_PATH_STRING in "${MAJOR_DIRECTORY_STRING}"/.documentation/package/*.md; do
        if [[ -f "${DOCUMENT_PATH_STRING}" ]]; then
            extract_documented_entry_list "${DOCUMENT_PATH_STRING}" | cut -f1
        fi
    done | sort -u
}

list_major_source_file() {
    local MAJOR_DIRECTORY_STRING="${1:?}"

    if [[ "." = "${MAJOR_DIRECTORY_STRING}" ]]; then
        list_repository_path '*.go' | grep -vE '_test\.go$|^\.|^v[0-9]|^integrations/' | sed 's|^|./|'

        return 0
    fi

    list_repository_path "${MAJOR_DIRECTORY_STRING}/*.go" | grep -vE '_test\.go$|/\.'
}

build_major_declaration_index() {
    local MAJOR_DIRECTORY_STRING="${1:?}"

    list_major_source_file "${MAJOR_DIRECTORY_STRING}" | index_declaration_from_source_list
}

index_declaration_from_source_list() {
    xargs -r awk '
        FNR == 1 { insideBlock = 0 }

        /^(const|var) \($/ { insideBlock = 1; next }

        1 == insideBlock && /^\)/ { insideBlock = 0; next }

        1 == insideBlock && 0 != match($0, /^    [A-Z][A-Za-z0-9_]*/) {
            print substr($0, 5, RLENGTH - 4) "\t" FILENAME
            next
        }

        0 != match($0, /^func \([a-zA-Z_][A-Za-z0-9_]* \*?[A-Za-z_][A-Za-z0-9_]*\) [A-Z][A-Za-z0-9_]*/) {
            declaration = substr($0, RSTART, RLENGTH)
            sub(/^func \([^)]*\) /, "", declaration)
            print declaration "\t" FILENAME
            next
        }

        0 != match($0, /^(func|type|const|var) [A-Z][A-Za-z0-9_]*/) {
            declaration = substr($0, RSTART, RLENGTH)
            sub(/^(func|type|const|var) /, "", declaration)
            print declaration "\t" FILENAME
            next
        }
    ' | sort -u
}

declare -A MAJOR_DECLARATION_STRING_MAP=()

load_major_declaration_index() {
    local MAJOR_DIRECTORY_STRING="${1:?}"

    local INDEX_LINE_STRING
    while IFS= read -r INDEX_LINE_STRING; do
        local INDEX_SYMBOL_STRING="${INDEX_LINE_STRING%%$'\t'*}"
        local INDEX_FILE_STRING="${INDEX_LINE_STRING#*$'\t'}"
        local INDEX_KEY_STRING="${MAJOR_DIRECTORY_STRING}"$'\t'"${INDEX_SYMBOL_STRING}"

        MAJOR_DECLARATION_STRING_MAP["${INDEX_KEY_STRING}"]="${MAJOR_DECLARATION_STRING_MAP[${INDEX_KEY_STRING}]:-}${INDEX_FILE_STRING}"$'\n'
    done < <(build_major_declaration_index "${MAJOR_DIRECTORY_STRING}")
}

find_declaring_file() {
    local MAJOR_DIRECTORY_STRING="${1:?}"
    local SYMBOL_STRING="${2:?}"
    local PACKAGE_DIRECTORY_STRING="${3:-}"

    local DECLARATION_STRING="${MAJOR_DECLARATION_STRING_MAP[${MAJOR_DIRECTORY_STRING}$'\t'${SYMBOL_STRING}]:-}"
    if [[ "" = "${DECLARATION_STRING}" ]]; then
        return 0
    fi

    if [[ "" = "${PACKAGE_DIRECTORY_STRING}" ]]; then
        head -1 <<<"${DECLARATION_STRING}"

        return 0
    fi

    local PACKAGE_PREFIX_STRING="${MAJOR_DIRECTORY_STRING}/${PACKAGE_DIRECTORY_STRING}/"

    printf '%s\n' "${DECLARATION_STRING}" | grep -F "${PACKAGE_PREFIX_STRING}" | head -1 || true
}

list_document_linked_package() {
    local DOCUMENT_PATH_STRING="${1:?}"

    awk '
        {
            rest = $0

            while (0 != match(rest, /\]\(\.\.\/\.\.\/[^)#]*\)/)) {
                closeStart = RSTART
                closeLength = RLENGTH
                target = substr(rest, closeStart + 8, closeLength - 9)
                rest = substr(rest, closeStart + closeLength)

                sub(/\/$/, "", target)

                if (target ~ /\.go$/) {
                    if (0 == match(target, /^.*\//)) {
                        continue
                    }

                    target = substr(target, 1, RLENGTH - 1)
                } else if (target ~ /\.md$/) {
                    continue
                }

                if ("" != target) {
                    linkCount[target] = linkCount[target] + 1
                }
            }
        }

        END {
            for (target in linkCount) {
                print linkCount[target] "\t" target
            }
        }
    ' "${DOCUMENT_PATH_STRING}" 2>/dev/null | sort -k2
}

list_document_mentioned_symbol() {
    local DOCUMENT_PATH_STRING="${1:?}"

    awk '
        {
            line = $0

            while (0 != match(line, /`[^`]+`/)) {
                token = substr(line, RSTART + 1, RLENGTH - 2)
                line = substr(line, RSTART + RLENGTH)

                sub(/^\(\*?[A-Za-z][A-Za-z0-9_]*\)\./, "", token)
                sub(/^[a-z][a-z0-9]*\./, "", token)

                if (0 != match(token, /^[A-Z][A-Za-z0-9_]*/)) {
                    print substr(token, 1, RLENGTH)
                }
            }
        }
    ' "${DOCUMENT_PATH_STRING}" 2>/dev/null | sort -u
}

list_integration_binding() {
    local GO_MOD_PATH_STRING
    while IFS= read -r GO_MOD_PATH_STRING; do
        local DIRECTORY_STRING="${GO_MOD_PATH_STRING%/go.mod}"

        case "/${DIRECTORY_STRING}/" in */.*/) continue ;; esac

        if [[ ! -f "${DIRECTORY_STRING}/README.md" ]]; then
            continue
        fi

        local MAJOR_STRING="."
        local FAMILY_STRING="${DIRECTORY_STRING#integrations/}"

        if [[ "${DIRECTORY_STRING}" =~ /(v[0-9]+)$ ]]; then
            MAJOR_STRING="${BASH_REMATCH[1]}"
            FAMILY_STRING="${FAMILY_STRING%/*}"
        fi

        printf '%s\t%s\t%s\t%s\n' "${FAMILY_STRING%%/*}" "${FAMILY_STRING}" "${MAJOR_STRING}" "${DIRECTORY_STRING}"
    done < <(list_repository_path 'integrations/*go.mod')
}

list_binding_source_file() {
    local DIRECTORY_STRING="${1:?}"

    local NESTED_DIRECTORY_STRING_LIST=()
    local NESTED_MODULE_PATH_STRING
    while IFS= read -r NESTED_MODULE_PATH_STRING; do
        local NESTED_DIRECTORY_STRING="${NESTED_MODULE_PATH_STRING%/go.mod}"

        if [[ "${NESTED_DIRECTORY_STRING}" = "${DIRECTORY_STRING}" ]]; then
            continue
        fi

        NESTED_DIRECTORY_STRING_LIST+=("${NESTED_DIRECTORY_STRING}/")
    done < <(list_repository_path "${DIRECTORY_STRING}/*go.mod")

    local SOURCE_PATH_STRING
    while IFS= read -r SOURCE_PATH_STRING; do
        case "${SOURCE_PATH_STRING}" in *_test.go) continue ;; esac

        case "/${SOURCE_PATH_STRING}" in */.*/*) continue ;; esac

        local NESTED_DIRECTORY_STRING
        local CLAIMED_INTEGER=0
        for NESTED_DIRECTORY_STRING in ${NESTED_DIRECTORY_STRING_LIST[@]+"${NESTED_DIRECTORY_STRING_LIST[@]}"}; do
            if [[ "${SOURCE_PATH_STRING}" = "${NESTED_DIRECTORY_STRING}"* ]]; then
                CLAIMED_INTEGER=1

                break
            fi
        done

        if [[ 1 -eq ${CLAIMED_INTEGER} ]]; then
            continue
        fi

        printf '%s\n' "${SOURCE_PATH_STRING}"
    done < <(list_repository_path "${DIRECTORY_STRING}/*.go")
}

list_binding_document() {
    local SUITE_STRING="${1:?}"
    local DIRECTORY_STRING="${2:?}"

    printf '%s\n' "${DIRECTORY_STRING}/README.md"

    local UMBRELLA_PATH_STRING="integrations/${SUITE_STRING}/README.md"

    if [[ "${DIRECTORY_STRING}/README.md" = "${UMBRELLA_PATH_STRING}" || ! -f "${UMBRELLA_PATH_STRING}" ]]; then
        return 0
    fi

    local RELATIVE_STRING="${DIRECTORY_STRING#integrations/${SUITE_STRING}/}"
    local UPWARD_STRING=""

    local SEGMENT_STRING
    while IFS= read -r SEGMENT_STRING; do
        UPWARD_STRING="${UPWARD_STRING}../"
    done < <(printf '%s\n' "${RELATIVE_STRING//\// }" | tr ' ' '\n')

    if grep -qF "](${UPWARD_STRING}README.md" "${DIRECTORY_STRING}/README.md" 2>/dev/null; then
        printf '%s\n' "${UMBRELLA_PATH_STRING}"
    fi
}

BASELINE_PATH_STRING=".dev/validate/documentation.baseline"

if [[ ! -f "${BASELINE_PATH_STRING}" ]]; then
    fail "the baseline is missing: ${BASELINE_PATH_STRING}. Without it every recorded divergence reads as new, so restore it rather than let the run invent a verdict"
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

    IFS='~' read -r ROW_MAJOR_STRING ROW_DOCUMENT_STRING ROW_SYMBOL_STRING ROW_REASON_STRING <<< "${BASELINE_LINE_STRING}"

    ROW_MAJOR_STRING="$(trim_field "${ROW_MAJOR_STRING}")"
    ROW_DOCUMENT_STRING="$(trim_field "${ROW_DOCUMENT_STRING}")"
    ROW_SYMBOL_STRING="$(trim_field "${ROW_SYMBOL_STRING}")"
    ROW_REASON_STRING="$(trim_field "${ROW_REASON_STRING}")"

    if [[ "" = "${ROW_MAJOR_STRING}" || "" = "${ROW_DOCUMENT_STRING}" || "" = "${ROW_SYMBOL_STRING}" || "" = "${ROW_REASON_STRING}" ]]; then
        println "  broken   ${BASELINE_PATH_STRING}:${BASELINE_LINE_NUMBER_INTEGER} does not split into major ~ document ~ symbol ~ reason"
        BROKEN_COUNT_INTEGER=$((BROKEN_COUNT_INTEGER + 1))

        continue
    fi

    if [[ "${ROW_SYMBOL_STRING}" == *"*"* || "${ROW_DOCUMENT_STRING}" == *"*"* ]]; then
        println "  broken   ${BASELINE_PATH_STRING}:${BASELINE_LINE_NUMBER_INTEGER} carries a wildcard, which would silently grow to cover the next gap: write one line per fact"
        BROKEN_COUNT_INTEGER=$((BROKEN_COUNT_INTEGER + 1))

        continue
    fi

    BASELINE_KEY_STRING="${ROW_MAJOR_STRING}"$'\t'"${ROW_DOCUMENT_STRING}"$'\t'"${ROW_SYMBOL_STRING}"

    if [[ "" != "${BASELINE_LINE_INTEGER_MAP[${BASELINE_KEY_STRING}]:-}" ]]; then
        println "  broken   ${BASELINE_PATH_STRING}:${BASELINE_LINE_NUMBER_INTEGER} repeats the entry first written at line ${BASELINE_LINE_INTEGER_MAP[${BASELINE_KEY_STRING}]}"
        BROKEN_COUNT_INTEGER=$((BROKEN_COUNT_INTEGER + 1))

        continue
    fi

    BASELINE_LINE_INTEGER_MAP["${BASELINE_KEY_STRING}"]="${BASELINE_LINE_NUMBER_INTEGER}"
    BASELINE_REASON_STRING_MAP["${BASELINE_KEY_STRING}"]="${ROW_REASON_STRING}"
    BASELINE_CONSUMED_INTEGER_MAP["${BASELINE_KEY_STRING}"]=0
done < "${BASELINE_PATH_STRING}"

GAP_COUNT_INTEGER=0
CHECKED_COUNT_INTEGER=0
UNRECORDED_COUNT_INTEGER=0
STALE_COUNT_INTEGER=0

declare -A FINDING_SEEN_INTEGER_MAP=()
declare -A MAJOR_INVENTORY_STRING_MAP=()
for MAJOR_DIRECTORY_STRING in "${MAJOR_DIRECTORY_STRING_LIST[@]}"; do
    MAJOR_INVENTORY_STRING_MAP["${MAJOR_DIRECTORY_STRING}"]=$'\n'"$(list_major_documented_symbol_inventory "${MAJOR_DIRECTORY_STRING}")"$'\n'
    load_major_declaration_index "${MAJOR_DIRECTORY_STRING}"
done

if [[ 1 -eq ${UNDOCUMENTED_MODE_INTEGER} ]]; then
    UNION_INVENTORY_STRING=$'\n'"$(
        for MAJOR_DIRECTORY_STRING in "${MAJOR_DIRECTORY_STRING_LIST[@]}"; do
            list_major_documented_symbol_inventory "${MAJOR_DIRECTORY_STRING}"
        done | sort -u
    )"$'\n'

    if [[ $'\n\n' = "${UNION_INVENTORY_STRING}" ]]; then
        fail "the documented inventory of every major is empty: the reading half is broken, and every symbol would read as undocumented"
    fi

    declare -A PACKAGE_LINK_COUNT_MAP=()

    for MAJOR_DIRECTORY_STRING in "${MAJOR_DIRECTORY_STRING_LIST[@]}"; do
        for DOCUMENT_PATH_STRING in "${MAJOR_DIRECTORY_STRING}"/.documentation/package/*.md; do
            if [[ ! -f "${DOCUMENT_PATH_STRING}" ]]; then
                continue
            fi

            DOCUMENT_NAME_STRING="$(basename "${DOCUMENT_PATH_STRING}")"

            while IFS=$'\t' read -r LINK_COUNT_INTEGER PACKAGE_DIRECTORY_STRING; do
                if [[ "" = "${PACKAGE_DIRECTORY_STRING}" ]]; then
                    continue
                fi

                if [[ ! -d "${MAJOR_DIRECTORY_STRING}/${PACKAGE_DIRECTORY_STRING}" ]]; then
                    continue
                fi

                PACKAGE_LINK_COUNT_MAP["${PACKAGE_DIRECTORY_STRING}"$'\t'"${DOCUMENT_NAME_STRING}"]=$((${PACKAGE_LINK_COUNT_MAP[${PACKAGE_DIRECTORY_STRING}$'\t'${DOCUMENT_NAME_STRING}]:-0} + LINK_COUNT_INTEGER))
            done < <(list_document_linked_package "${DOCUMENT_PATH_STRING}")
        done
    done

    declare -A PACKAGE_DOCUMENT_STRING_MAP=()
    for PACKAGE_DOCUMENT_KEY_STRING in "${!PACKAGE_LINK_COUNT_MAP[@]}"; do
        PACKAGE_DIRECTORY_STRING="${PACKAGE_DOCUMENT_KEY_STRING%%$'\t'*}"
        DOCUMENT_NAME_STRING="${PACKAGE_DOCUMENT_KEY_STRING#*$'\t'}"

        OWNING_DOCUMENT_STRING="${PACKAGE_DOCUMENT_STRING_MAP[${PACKAGE_DIRECTORY_STRING}]:-}"
        if [[ "" != "${OWNING_DOCUMENT_STRING}" ]]; then
            OWNING_COUNT_INTEGER="${PACKAGE_LINK_COUNT_MAP[${PACKAGE_DIRECTORY_STRING}$'\t'${OWNING_DOCUMENT_STRING}]}"
            CANDIDATE_COUNT_INTEGER="${PACKAGE_LINK_COUNT_MAP[${PACKAGE_DOCUMENT_KEY_STRING}]}"

            if [[ ${CANDIDATE_COUNT_INTEGER} -lt ${OWNING_COUNT_INTEGER} ]]; then
                continue
            fi

            if [[ ${CANDIDATE_COUNT_INTEGER} -eq ${OWNING_COUNT_INTEGER} && "${DOCUMENT_NAME_STRING}" > "${OWNING_DOCUMENT_STRING}" ]]; then
                continue
            fi
        fi

        PACKAGE_DOCUMENT_STRING_MAP["${PACKAGE_DIRECTORY_STRING}"]="${DOCUMENT_NAME_STRING}"
    done

    COVERED_PACKAGE_COUNT_INTEGER=${#PACKAGE_DOCUMENT_STRING_MAP[@]}

    if [[ 0 -eq ${COVERED_PACKAGE_COUNT_INTEGER} ]]; then
        fail "no document links to a package: every symbol would be counted outside a covered package and nothing would be listed"
    fi

    declare -A DOCUMENT_MENTION_STRING_MAP=()
    for MAJOR_DIRECTORY_STRING in "${MAJOR_DIRECTORY_STRING_LIST[@]}"; do
        for DOCUMENT_PATH_STRING in "${MAJOR_DIRECTORY_STRING}"/.documentation/package/*.md; do
            if [[ ! -f "${DOCUMENT_PATH_STRING}" ]]; then
                continue
            fi

            DOCUMENT_MENTION_STRING_MAP["${MAJOR_DIRECTORY_STRING}"$'\t'"$(basename "${DOCUMENT_PATH_STRING}")"]=$'\n'"$(list_document_mentioned_symbol "${DOCUMENT_PATH_STRING}")"$'\n'
        done
    done

    TOTAL_LISTED_COUNT_INTEGER=0
    TOTAL_MENTIONED_COUNT_INTEGER=0
    TOTAL_OUTSIDE_COUNT_INTEGER=0

    for MAJOR_DIRECTORY_STRING in "${MAJOR_DIRECTORY_STRING_LIST[@]}"; do
        DECLARED_COUNT_INTEGER=0
        MAJOR_LISTED_COUNT_INTEGER=0
        MAJOR_OUTSIDE_COUNT_INTEGER=0

        declare -A DOCUMENT_ROW_STRING_MAP=()
        declare -A DOCUMENT_DECLARED_COUNT_MAP=()
        declare -A DOCUMENT_ENROLLED_COUNT_MAP=()

        while IFS=$'\t' read -r SYMBOL_STRING DECLARING_FILE_STRING; do
            if [[ "" = "${SYMBOL_STRING}" ]]; then
                continue
            fi

            DECLARED_COUNT_INTEGER=$((DECLARED_COUNT_INTEGER + 1))

            PACKAGE_DIRECTORY_STRING="$(dirname "${DECLARING_FILE_STRING}")"
            PACKAGE_DIRECTORY_STRING="${PACKAGE_DIRECTORY_STRING#./}"
            if [[ "." != "${MAJOR_DIRECTORY_STRING}" ]]; then
                PACKAGE_DIRECTORY_STRING="${PACKAGE_DIRECTORY_STRING#"${MAJOR_DIRECTORY_STRING}"/}"
            fi

            DOCUMENT_NAME_STRING="${PACKAGE_DOCUMENT_STRING_MAP[${PACKAGE_DIRECTORY_STRING}]:-}"
            if [[ "" = "${DOCUMENT_NAME_STRING}" ]]; then
                MAJOR_OUTSIDE_COUNT_INTEGER=$((MAJOR_OUTSIDE_COUNT_INTEGER + 1))

                continue
            fi

            if [[ "" != "${FILTER_STRING}" \
                && "${DOCUMENT_NAME_STRING}" != *"${FILTER_STRING}"* \
                && "${PACKAGE_DIRECTORY_STRING}" != *"${FILTER_STRING}"* ]]; then
                continue
            fi

            DOCUMENT_DECLARED_COUNT_MAP["${DOCUMENT_NAME_STRING}"]=$((${DOCUMENT_DECLARED_COUNT_MAP[${DOCUMENT_NAME_STRING}]:-0} + 1))

            if [[ "${UNION_INVENTORY_STRING}" == *$'\n'"${SYMBOL_STRING}"$'\n'* ]]; then
                DOCUMENT_ENROLLED_COUNT_MAP["${DOCUMENT_NAME_STRING}"]=$((${DOCUMENT_ENROLLED_COUNT_MAP[${DOCUMENT_NAME_STRING}]:-0} + 1))

                continue
            fi

            EVIDENCE_STRING="absent   "
            if [[ "${DOCUMENT_MENTION_STRING_MAP[${MAJOR_DIRECTORY_STRING}$'\t'${DOCUMENT_NAME_STRING}]:-}" == *$'\n'"${SYMBOL_STRING}"$'\n'* ]]; then
                EVIDENCE_STRING="mentioned"
                TOTAL_MENTIONED_COUNT_INTEGER=$((TOTAL_MENTIONED_COUNT_INTEGER + 1))
            fi

            DOCUMENT_ROW_STRING_MAP["${DOCUMENT_NAME_STRING}"]+="    ${EVIDENCE_STRING}  $(printf '%-42s' "${SYMBOL_STRING}")  ${DECLARING_FILE_STRING}"$'\n'
            MAJOR_LISTED_COUNT_INTEGER=$((MAJOR_LISTED_COUNT_INTEGER + 1))
        done < <(build_major_declaration_index "${MAJOR_DIRECTORY_STRING}")

        if [[ 0 -eq ${DECLARED_COUNT_INTEGER} ]]; then
            fail "${MAJOR_DIRECTORY_STRING} declares nothing: the declaring half is broken, and an empty report would read as a documented major"
        fi

        println ""
        info "${MAJOR_DIRECTORY_STRING}: ${DECLARED_COUNT_INTEGER} exported declaration(s), ${MAJOR_OUTSIDE_COUNT_INTEGER} in a package no document covers"

        for DOCUMENT_NAME_STRING in $(printf '%s\n' "${!DOCUMENT_DECLARED_COUNT_MAP[@]}" | sort); do
            println "  ${DOCUMENT_NAME_STRING}: ${DOCUMENT_ENROLLED_COUNT_MAP[${DOCUMENT_NAME_STRING}]:-0} of ${DOCUMENT_DECLARED_COUNT_MAP[${DOCUMENT_NAME_STRING}]} enrolled"

            if [[ "" != "${DOCUMENT_ROW_STRING_MAP[${DOCUMENT_NAME_STRING}]:-}" ]]; then
                printf '%s' "${DOCUMENT_ROW_STRING_MAP[${DOCUMENT_NAME_STRING}]}" | sort
            fi
        done

        TOTAL_LISTED_COUNT_INTEGER=$((TOTAL_LISTED_COUNT_INTEGER + MAJOR_LISTED_COUNT_INTEGER))
        TOTAL_OUTSIDE_COUNT_INTEGER=$((TOTAL_OUTSIDE_COUNT_INTEGER + MAJOR_OUTSIDE_COUNT_INTEGER))

        unset DOCUMENT_ROW_STRING_MAP DOCUMENT_DECLARED_COUNT_MAP DOCUMENT_ENROLLED_COUNT_MAP
    done

    declare -A FAMILY_UNION_INVENTORY_STRING_MAP=()
    declare -A BINDING_MENTION_STRING_MAP=()
    declare -A BINDING_FAMILY_STRING_MAP=()

    BINDING_DIRECTORY_STRING_LIST=()

    while IFS=$'\t' read -r SUITE_STRING FAMILY_STRING BINDING_MAJOR_STRING BINDING_DIRECTORY_STRING; do
        BINDING_DIRECTORY_STRING_LIST+=("${BINDING_DIRECTORY_STRING}")
        BINDING_FAMILY_STRING_MAP["${BINDING_DIRECTORY_STRING}"]="${FAMILY_STRING}"

        while IFS= read -r BINDING_DOCUMENT_PATH_STRING; do
            FAMILY_UNION_INVENTORY_STRING_MAP["${FAMILY_STRING}"]+=$'\n'"$(
                extract_documented_entry_list "${BINDING_DOCUMENT_PATH_STRING}" relative | cut -f1 | sort -u
            )"$'\n'

            BINDING_MENTION_STRING_MAP["${BINDING_DIRECTORY_STRING}"]+=$'\n'"$(
                list_document_mentioned_symbol "${BINDING_DOCUMENT_PATH_STRING}"
            )"$'\n'
        done < <(list_binding_document "${SUITE_STRING}" "${BINDING_DIRECTORY_STRING}")
    done < <(list_integration_binding)

    if [[ 0 -eq ${#BINDING_DIRECTORY_STRING_LIST[@]} ]]; then
        fail "no integration binding was discovered: every binding would be missing from the report rather than documented"
    fi

    for BINDING_DIRECTORY_STRING in "${BINDING_DIRECTORY_STRING_LIST[@]}"; do
        if [[ "" != "${FILTER_STRING}" && "${BINDING_DIRECTORY_STRING}" != *"${FILTER_STRING}"* ]]; then
            continue
        fi

        FAMILY_STRING="${BINDING_FAMILY_STRING_MAP[${BINDING_DIRECTORY_STRING}]}"

        BINDING_DECLARED_COUNT_INTEGER=0
        BINDING_ENROLLED_COUNT_INTEGER=0
        BINDING_ROW_STRING=""

        while IFS=$'\t' read -r SYMBOL_STRING DECLARING_FILE_STRING; do
            if [[ "" = "${SYMBOL_STRING}" ]]; then
                continue
            fi

            BINDING_DECLARED_COUNT_INTEGER=$((BINDING_DECLARED_COUNT_INTEGER + 1))

            if [[ "${FAMILY_UNION_INVENTORY_STRING_MAP[${FAMILY_STRING}]:-}" == *$'\n'"${SYMBOL_STRING}"$'\n'* ]]; then
                BINDING_ENROLLED_COUNT_INTEGER=$((BINDING_ENROLLED_COUNT_INTEGER + 1))

                continue
            fi

            EVIDENCE_STRING="absent   "
            if [[ "${BINDING_MENTION_STRING_MAP[${BINDING_DIRECTORY_STRING}]:-}" == *$'\n'"${SYMBOL_STRING}"$'\n'* ]]; then
                EVIDENCE_STRING="mentioned"
                TOTAL_MENTIONED_COUNT_INTEGER=$((TOTAL_MENTIONED_COUNT_INTEGER + 1))
            fi

            BINDING_ROW_STRING+="    ${EVIDENCE_STRING}  $(printf '%-42s' "${SYMBOL_STRING}")  ${DECLARING_FILE_STRING}"$'\n'
            TOTAL_LISTED_COUNT_INTEGER=$((TOTAL_LISTED_COUNT_INTEGER + 1))
        done < <(list_binding_source_file "${BINDING_DIRECTORY_STRING}" | index_declaration_from_source_list)

        println ""
        println "  ${BINDING_DIRECTORY_STRING}/README.md: ${BINDING_ENROLLED_COUNT_INTEGER} of ${BINDING_DECLARED_COUNT_INTEGER} enrolled"

        if [[ "" != "${BINDING_ROW_STRING}" ]]; then
            printf '%s' "${BINDING_ROW_STRING}" | sort
        fi
    done

    println ""
    info "${TOTAL_LISTED_COUNT_INTEGER} symbol/document row(s) enrolled in no entry list of any major, ${TOTAL_MENTIONED_COUNT_INTEGER} of them mentioned by the covering document; ${TOTAL_OUTSIDE_COUNT_INTEGER} symbol(s) outside every covered package"
    success "reported without a verdict: whether a door deserves an entry is read at the site"

    exit 0
fi

DOCUMENT_NAME_STRING_LIST=()
while IFS= read -r DOCUMENT_PATH_STRING; do
    DOCUMENT_NAME_STRING_LIST+=("$(basename "${DOCUMENT_PATH_STRING}")")
done < <(find .documentation/package -name "*.md" | sort)

for DOCUMENT_NAME_STRING in "${DOCUMENT_NAME_STRING_LIST[@]}"; do
    ENTRY_UNION_STRING="$(
        for MAJOR_DIRECTORY_STRING in "${DEMANDING_MAJOR_DIRECTORY_STRING_LIST[@]}"; do
            DOCUMENT_PATH_STRING="${MAJOR_DIRECTORY_STRING}/.documentation/package/${DOCUMENT_NAME_STRING}"
            if [[ -f "${DOCUMENT_PATH_STRING}" ]]; then
                extract_documented_entry_list "${DOCUMENT_PATH_STRING}"
            fi
        done | sort -u
    )"

    while IFS=$'\t' read -r SYMBOL_STRING PACKAGE_DIRECTORY_STRING; do
        if [[ "" = "${SYMBOL_STRING}" ]]; then
            continue
        fi

        for MAJOR_DIRECTORY_STRING in "${MAJOR_DIRECTORY_STRING_LIST[@]}"; do
            DOCUMENT_PATH_STRING="${MAJOR_DIRECTORY_STRING}/.documentation/package/${DOCUMENT_NAME_STRING}"
            if [[ ! -f "${DOCUMENT_PATH_STRING}" ]]; then
                continue
            fi

            CHECKED_COUNT_INTEGER=$((CHECKED_COUNT_INTEGER + 1))

            if [[ "${MAJOR_INVENTORY_STRING_MAP[${MAJOR_DIRECTORY_STRING}]}" == *$'\n'"${SYMBOL_STRING}"$'\n'* ]]; then
                continue
            fi

            DECLARING_FILE_STRING="$(find_declaring_file "${MAJOR_DIRECTORY_STRING}" "${SYMBOL_STRING}" "${PACKAGE_DIRECTORY_STRING}")"
            if [[ "" = "${DECLARING_FILE_STRING}" ]]; then
                continue
            fi

            FINDING_KEY_STRING="${MAJOR_DIRECTORY_STRING}"$'\t'"${DOCUMENT_NAME_STRING}"$'\t'"${SYMBOL_STRING}"

            if [[ "" != "${FINDING_SEEN_INTEGER_MAP[${FINDING_KEY_STRING}]:-}" ]]; then
                continue
            fi

            FINDING_SEEN_INTEGER_MAP["${FINDING_KEY_STRING}"]=1
            GAP_COUNT_INTEGER=$((GAP_COUNT_INTEGER + 1))

            if [[ "" != "${BASELINE_LINE_INTEGER_MAP[${FINDING_KEY_STRING}]:-}" ]]; then
                BASELINE_CONSUMED_INTEGER_MAP["${FINDING_KEY_STRING}"]=$((BASELINE_CONSUMED_INTEGER_MAP[${FINDING_KEY_STRING}] + 1))

                continue
            fi

            println "  gap  ${DOCUMENT_NAME_STRING}: ${MAJOR_DIRECTORY_STRING} declares ${SYMBOL_STRING} in ${DECLARING_FILE_STRING} and does not document it"
            UNRECORDED_COUNT_INTEGER=$((UNRECORDED_COUNT_INTEGER + 1))
        done
    done <<< "${ENTRY_UNION_STRING}"
done

declare -A FAMILY_INVENTORY_STRING_MAP=()
declare -A BINDING_DECLARATION_STRING_MAP=()
declare -A BINDING_DIRECTORY_STRING_MAP=()
declare -A FAMILY_SUITE_STRING_MAP=()

FAMILY_STRING_LIST=()
BINDING_DOCUMENT_COUNT_INTEGER=0

while IFS=$'\t' read -r SUITE_STRING FAMILY_STRING BINDING_MAJOR_STRING BINDING_DIRECTORY_STRING; do
    if [[ "" = "${FAMILY_SUITE_STRING_MAP[${FAMILY_STRING}]:-}" ]]; then
        FAMILY_STRING_LIST+=("${FAMILY_STRING}")
        FAMILY_SUITE_STRING_MAP["${FAMILY_STRING}"]="${SUITE_STRING}"
    fi

    BINDING_DIRECTORY_STRING_MAP["${FAMILY_STRING}"$'\t'"${BINDING_MAJOR_STRING}"]="${BINDING_DIRECTORY_STRING}"
    BINDING_DOCUMENT_COUNT_INTEGER=$((BINDING_DOCUMENT_COUNT_INTEGER + 1))

    while IFS= read -r BINDING_DOCUMENT_PATH_STRING; do
        FAMILY_INVENTORY_STRING_MAP["${FAMILY_STRING}"$'\t'"${BINDING_MAJOR_STRING}"]+=$'\n'"$(
            extract_documented_entry_list "${BINDING_DOCUMENT_PATH_STRING}" relative | cut -f1 | sort -u
        )"$'\n'
    done < <(list_binding_document "${SUITE_STRING}" "${BINDING_DIRECTORY_STRING}")

    while IFS=$'\t' read -r INDEX_SYMBOL_STRING INDEX_FILE_STRING; do
        if [[ "" = "${INDEX_SYMBOL_STRING}" ]]; then
            continue
        fi

        BINDING_DECLARATION_STRING_MAP["${FAMILY_STRING}"$'\t'"${BINDING_MAJOR_STRING}"$'\t'"${INDEX_SYMBOL_STRING}"]="${INDEX_FILE_STRING}"
    done < <(list_binding_source_file "${BINDING_DIRECTORY_STRING}" | index_declaration_from_source_list)
done < <(list_integration_binding)

if [[ 0 -eq ${BINDING_DOCUMENT_COUNT_INTEGER} ]]; then
    fail "no integration binding was discovered: the corpus would be empty and every binding would read as agreeing with every other"
fi

for FAMILY_STRING in ${FAMILY_STRING_LIST[@]+"${FAMILY_STRING_LIST[@]}"}; do
    SUITE_STRING="${FAMILY_SUITE_STRING_MAP[${FAMILY_STRING}]}"
    DOCUMENT_NAME_STRING="integrations/${FAMILY_STRING}/README.md"

    ENTRY_UNION_STRING="$(
        for MAJOR_DIRECTORY_STRING in "${DEMANDING_MAJOR_DIRECTORY_STRING_LIST[@]}"; do
            BINDING_DIRECTORY_STRING="${BINDING_DIRECTORY_STRING_MAP[${FAMILY_STRING}$'\t'${MAJOR_DIRECTORY_STRING}]:-}"
            if [[ "" != "${BINDING_DIRECTORY_STRING}" ]]; then
                extract_documented_entry_list "${BINDING_DIRECTORY_STRING}/README.md" relative | cut -f1
            fi
        done | sort -u
    )"

    while IFS= read -r SYMBOL_STRING; do
        if [[ "" = "${SYMBOL_STRING}" ]]; then
            continue
        fi

        for MAJOR_DIRECTORY_STRING in "${MAJOR_DIRECTORY_STRING_LIST[@]}"; do
            BINDING_DIRECTORY_STRING="${BINDING_DIRECTORY_STRING_MAP[${FAMILY_STRING}$'\t'${MAJOR_DIRECTORY_STRING}]:-}"
            if [[ "" = "${BINDING_DIRECTORY_STRING}" ]]; then
                continue
            fi

            CHECKED_COUNT_INTEGER=$((CHECKED_COUNT_INTEGER + 1))

            if [[ "${FAMILY_INVENTORY_STRING_MAP[${FAMILY_STRING}$'\t'${MAJOR_DIRECTORY_STRING}]:-}" == *$'\n'"${SYMBOL_STRING}"$'\n'* ]]; then
                continue
            fi

            DECLARING_FILE_STRING="${BINDING_DECLARATION_STRING_MAP[${FAMILY_STRING}$'\t'${MAJOR_DIRECTORY_STRING}$'\t'${SYMBOL_STRING}]:-}"
            if [[ "" = "${DECLARING_FILE_STRING}" ]]; then
                continue
            fi

            FINDING_KEY_STRING="${MAJOR_DIRECTORY_STRING}"$'\t'"${DOCUMENT_NAME_STRING}"$'\t'"${SYMBOL_STRING}"

            if [[ "" != "${FINDING_SEEN_INTEGER_MAP[${FINDING_KEY_STRING}]:-}" ]]; then
                continue
            fi

            FINDING_SEEN_INTEGER_MAP["${FINDING_KEY_STRING}"]=1
            GAP_COUNT_INTEGER=$((GAP_COUNT_INTEGER + 1))

            if [[ "" != "${BASELINE_LINE_INTEGER_MAP[${FINDING_KEY_STRING}]:-}" ]]; then
                BASELINE_CONSUMED_INTEGER_MAP["${FINDING_KEY_STRING}"]=$((BASELINE_CONSUMED_INTEGER_MAP[${FINDING_KEY_STRING}] + 1))

                continue
            fi

            println "  gap  ${DOCUMENT_NAME_STRING}: ${MAJOR_DIRECTORY_STRING} declares ${SYMBOL_STRING} in ${DECLARING_FILE_STRING} and does not document it"
            UNRECORDED_COUNT_INTEGER=$((UNRECORDED_COUNT_INTEGER + 1))
        done
    done <<< "${ENTRY_UNION_STRING}"
done

for BASELINE_KEY_STRING in "${!BASELINE_CONSUMED_INTEGER_MAP[@]}"; do
    if [[ 0 -lt ${BASELINE_CONSUMED_INTEGER_MAP[${BASELINE_KEY_STRING}]} ]]; then
        continue
    fi

    println "  stale    ${BASELINE_PATH_STRING}:${BASELINE_LINE_INTEGER_MAP[${BASELINE_KEY_STRING}]} excuses a gap that no longer exists — delete the line (${BASELINE_REASON_STRING_MAP[${BASELINE_KEY_STRING}]})"
    STALE_COUNT_INTEGER=$((STALE_COUNT_INTEGER + 1))
done

info "checked ${CHECKED_COUNT_INTEGER} symbol/major pairs across ${#DOCUMENT_NAME_STRING_LIST[@]} package documents and ${BINDING_DOCUMENT_COUNT_INTEGER} integration bindings"
info "${GAP_COUNT_INTEGER} gap(s): $((GAP_COUNT_INTEGER - UNRECORDED_COUNT_INTEGER)) recorded in the baseline, ${UNRECORDED_COUNT_INTEGER} not"

if [[ 0 -lt ${BROKEN_COUNT_INTEGER} ]]; then
    fail "${BROKEN_COUNT_INTEGER} unreadable baseline line(s): no verdict is possible over a baseline that does not parse"
fi

FAILED_CHECK_COUNT_INTEGER=0

if [[ 0 -lt ${UNRECORDED_COUNT_INTEGER} ]]; then
    error "${UNRECORDED_COUNT_INTEGER} documentation gap(s): a major ships a symbol another major documents, and does not document it"
    FAILED_CHECK_COUNT_INTEGER=$((FAILED_CHECK_COUNT_INTEGER + 1))
fi

if [[ 0 -lt ${STALE_COUNT_INTEGER} ]]; then
    error "${STALE_COUNT_INTEGER} stale baseline line(s): the gap each one excuses has been closed, so the line has to go"
    FAILED_CHECK_COUNT_INTEGER=$((FAILED_CHECK_COUNT_INTEGER + 1))
fi

COMMENT_BASELINE_PATH_STRING=".dev/validate/comment.baseline"

if [[ ! -f "${COMMENT_BASELINE_PATH_STRING}" ]]; then
    fail "the baseline is missing: ${COMMENT_BASELINE_PATH_STRING}. Without it every history clause reads as new, so restore it rather than let the run invent a verdict"
fi

COMMENT_FROZEN_BASELINE_PATH_STRING=".dev/validate/comment-frozen.baseline"

if [[ ! -f "${COMMENT_FROZEN_BASELINE_PATH_STRING}" ]]; then
    fail "the baseline is missing: ${COMMENT_FROZEN_BASELINE_PATH_STRING}. Without it every history clause reads as new, so restore it rather than let the run invent a verdict"
fi

list_history_comment_count() {
    awk '
        function occurrences(text, pattern,    total) {
            total = 0
            while (0 < match(text, pattern)) {
                total++
                text = substr(text, RSTART + RLENGTH)
            }
            return total
        }
        function count_history(text,    lowered, remaining, position, prefix, total, consumed) {
            lowered = tolower(text)
            gsub(/[ \t]+/, " ", lowered)
            total = 0
            remaining = lowered
            consumed = 0
            while (0 < (position = index(remaining, "used to"))) {
                prefix = substr(lowered, 1, consumed + position - 1)
                if (prefix !~ /[a-z]$/ && prefix !~ /(^|[^a-z])(is|are|be|been|being) $/) {
                    total++
                }
                consumed += position + 6
                remaining = substr(remaining, position + 7)
            }
            total += occurrences(lowered, "(^|[^a-z])measured([^a-z]|$)")
            total += occurrences(lowered, "the old ")
            total += occurrences(lowered, "(^|[^a-z])previously([^a-z]|$)")
            total += occurrences(lowered, "until now")
            total += occurrences(lowered, "before the (fix|change)")
            total += occurrences(lowered, "this change")
            total += occurrences(lowered, "the previous (form|tree|code|version|shape|behaviou?r|implementation)")
            total += occurrences(lowered, "(^|[^a-z])no longer([^a-z]|$)")
            total += occurrences(lowered, "(^|[^a-z])was (answered|handed|refused|called|served|routed|recorded|reported)([^a-z]|$)")
            total += occurrences(lowered, "(^|[^a-z])had been([^a-z]|$)")
            total += occurrences(lowered, "(^|[^a-z])pre-repair([^a-z]|$)")
            total += occurrences(lowered, "inverted with the ")
            total += occurrences(lowered, "(^|[^a-z])the repairs?([^a-z]|$)")
            return total
        }
        BEGIN {
            stop_pattern_list["code"] = "[\"`\047/]"
            stop_pattern_list["string"] = "[\"\\\\]"
            stop_pattern_list["raw"] = "`"
            stop_pattern_list["rune"] = "[\047\\\\]"
        }
        FNR == 1 { state = "code"; block_text = "" }
        {
            line = $0
            sub(/\r$/, "", line)
            text = ""
            line_length = length(line)
            cursor = 1
            while (cursor <= line_length) {
                if ("block" == state) {
                    rest = substr(line, cursor)
                    if (0 == (position = index(rest, "*/"))) { block_text = block_text rest; break }
                    text = text " " block_text substr(rest, 1, position - 1)
                    state = "code"
                    block_text = ""
                    cursor += position + 1
                    continue
                }
                if (0 == match(substr(line, cursor), stop_pattern_list[state])) { break }
                cursor += RSTART - 1
                character = substr(line, cursor, 1)
                pair = substr(line, cursor, 2)
                if ("string" == state) {
                    if ("\\" == character) { cursor += 2; continue }
                    if ("\"" == character) { state = "code" }
                } else if ("raw" == state) {
                    if ("`" == character) { state = "code" }
                } else if ("rune" == state) {
                    if ("\\" == character) { cursor += 2; continue }
                    if ("\047" == character) { state = "code" }
                } else {
                    if ("/*" == pair) { state = "block"; block_text = ""; cursor += 2; continue }
                    if ("//" == pair) {
                        rest = substr(line, cursor + 2)
                        if (rest !~ /^go:/ && rest !~ /^ Code generated/) { text = text rest }
                        break
                    }
                    if ("\"" == character) { state = "string" }
                    else if ("`" == character) { state = "raw" }
                    else if ("\047" == character) { state = "rune" }
                }
                cursor++
            }
            if ("block" == state) { block_text = block_text " " }
            if ("" != text) {
                found = count_history(text)
                if (0 < found) { history[FILENAME] += found }
            }
        }
        END { for (path in history) { print path "\t" history[path] } }
    ' "$@" | sort
}

TEMPORARY_PATH_STRING_LIST=()
remove_temporary_path() {
    if [[ 0 -lt ${#TEMPORARY_PATH_STRING_LIST[@]} ]]; then
        rm -rf "${TEMPORARY_PATH_STRING_LIST[@]}"
    fi
}
trap remove_temporary_path EXIT

COMMENT_CONTROL_DIRECTORY_STRING="$(mktemp -d)"
TEMPORARY_PATH_STRING_LIST+=("${COMMENT_CONTROL_DIRECTORY_STRING}")

printf '%s\n' \
    'package control' \
    '' \
    '/* Run answers the result. This used to panic and used to hang. */' \
    'func Run() {' \
    '    value := 1 // measured on the probe' \
    '    _ = value' \
    '}' \
    '' \
    '/* Serve answers the page. The request was' \
    '   refused before the route. */' \
    "const quote = '\"' // the guard previously panicked" \
    "const apostrophe = '\\'' // the guard had been slow" \
    'const escaped = "a \" b"' \
    'const address = "http://host/path used to"' \
    '// the guard no longer panics and no longer hangs' \
    '/* Handle answers the page. The request was' \
    'routed before the check. */' \
    '// Previously the guard hung, inverted with the pre-repair parse the repair replaced' \
    '// the repairs replaced the parse' \
    '/* Mount answers the page. The page was*//*recorded before the check. */' \
    $'/* Route answers the page. The request was\r' \
    $'served before the check. */\r' \
    '// the old guard until now read this change as the previous form before the fix' \
    'const raw = `x` // the guard previously hung' \
    'const plain = "x" // the guard was recorded' \
    '//measured once, then previously' \
    '//previously hung and no longer' \
    '//no longer the guard was answered' \
    '//was handed back, had been' \
    '//had been slow before pre-repair' \
    '//pre-repair code, the repairs' \
    '//the repair then measured' \
    '// the request was refused was handed back' \
    '// before the change the previous tree, the previous code, the previous version, the previous shape, the previous behaviour, the previous behavior, the previous implementation, it was answered, was handed, was called, was reported' \
    '/* Probe answers the page. The request was' \
    $'\thanded before the check. */' \
    "// the guard doesn't panic" \
    '// the guard was called once' \
    '/* the guard had been slow */ // the present answer' \
    '// this used toused to hang' \
    '// it used to hang, used to panic and used to leak' \
    '// (measured), (previously), (no longer), (had been), (pre-repair), (the repairs), (was answered).' \
    '// v2used to hang' \
    '// the guard previously read go:generate' \
    '// the guard previously read Code generated' \
    '// 1measured1 2previously2 3no longer3 4was answered4 5had been5 6pre-repair6 7the repairs7' \
    'const tail = "a\\" // the guard previously hung' \
    "const slash = '\\\\' // the guard had been slow" \
    '// the handler is fast, so this used to hang' \
    '// the guard zis used to hang and ais used to leak' \
    '//go the guard previously hung' \
    'func Serve() {}' > "${COMMENT_CONTROL_DIRECTORY_STRING}/positive.go"

printf '%s\n' \
    'package control' \
    '' \
    '// the guard previously hung' \
    '/* the file ends inside this comment' > "${COMMENT_CONTROL_DIRECTORY_STRING}/unterminated.go"

printf '%s\n' \
    'package control' \
    '' \
    '//go:generate echo used to' \
    'const message = "this used to fail, measured"' \
    'const query = `/* used to' \
    'the old */ previously`' \
    "const quote = '\"'" \
    '/* Handler is used to serve the request. */' \
    'const escaped = "a \" no longer used to"' \
    "var pair = []any{'\\'', \"was refused\"}" \
    '/* Server is' \
    '   used to answer. */' \
    '// a container that refused to build' \
    '// Code generated by a tool; this used to be measured.' \
    '// bathe repairmen before the unmeasured runs' \
    '// apreviously, previouslyx, ano longer, no longers, awas answered, was answeredx, ahad been, had beens' \
    '// apre-repair, pre-repairs, the older, inverted with thesis, athe repair, the repairman, measuredly' \
    '// handles are used to, be used to, been used to, being used to serve' \
    '//is used to serve the page' \
    '//be used to serve the page' \
    $'// the guard measu\rred once' \
    '// zused to hang, aused to leak' \
    '// zmeasured measuredz zpreviously previouslyz zno longer no longerz zwas answered was answeredz' \
    '// zhad been had beenz zpre-repair pre-repairz zthe repairs the repairsz' \
    '// ameasured measureda apreviously previouslya ano longer no longera awas answered was answereda' \
    '// ahad been had beena apre-repair pre-repaira athe repairs the repairsa' \
    'type Handler struct{}' > "${COMMENT_CONTROL_DIRECTORY_STRING}/negative.go"

COMMENT_CONTROL_OUTPUT_STRING="$(list_history_comment_count "${COMMENT_CONTROL_DIRECTORY_STRING}/positive.go" "${COMMENT_CONTROL_DIRECTORY_STRING}/unterminated.go" "${COMMENT_CONTROL_DIRECTORY_STRING}/negative.go")"
if [[ "${COMMENT_CONTROL_DIRECTORY_STRING}/positive.go"$'\t'"81"$'\n'"${COMMENT_CONTROL_DIRECTORY_STRING}/unterminated.go"$'\t'"1" != "${COMMENT_CONTROL_OUTPUT_STRING}" ]]; then
    fail "the history comment control failed: expected the planted file with 81 and the unterminated one with 1, read [${COMMENT_CONTROL_OUTPUT_STRING}] — no verdict over the tree is possible"
fi

check_comment_baseline() {
    local baseline_path_string="$1"
    local scope_string="$2"
    shift 2

    local -A baseline_count_integer_map=()
    local -A baseline_line_integer_map=()
    local -A seen_integer_map=()
    local broken_count_integer=0
    local line_number_integer=0
    local history_total_integer=0
    local over_count_integer=0
    local under_count_integer=0
    local line_string row_path_string row_count_string path_string count_string allowed_integer

    while IFS= read -r line_string || [[ "" != "${line_string}" ]]; do
        line_number_integer=$((line_number_integer + 1))

        if [[ "" = "${line_string// /}" ]]; then
            continue
        fi

        case "${line_string}" in \#*) continue ;; esac

        IFS='~' read -r row_path_string row_count_string <<< "${line_string}"
        row_path_string="$(trim_field "${row_path_string}")"
        row_count_string="$(trim_field "${row_count_string}")"

        if [[ "" = "${row_path_string}" || ! "${row_count_string}" =~ ^[1-9][0-9]*$ ]]; then
            println "  broken   ${baseline_path_string}:${line_number_integer} does not split into path ~ positive count"
            broken_count_integer=$((broken_count_integer + 1))

            continue
        fi

        if [[ "" != "${baseline_line_integer_map[${row_path_string}]:-}" ]]; then
            println "  broken   ${baseline_path_string}:${line_number_integer} repeats the path first written at line ${baseline_line_integer_map[${row_path_string}]}"
            broken_count_integer=$((broken_count_integer + 1))

            continue
        fi

        baseline_line_integer_map["${row_path_string}"]="${line_number_integer}"
        baseline_count_integer_map["${row_path_string}"]="${row_count_string}"
    done < "${baseline_path_string}"

    if [[ 0 -lt ${broken_count_integer} ]]; then
        fail "${broken_count_integer} unreadable line(s) in ${baseline_path_string}: no verdict is possible over a baseline that does not parse"
    fi

    while IFS=$'\t' read -r path_string count_string; do
        if [[ "" = "${path_string}" ]]; then
            continue
        fi

        seen_integer_map["${path_string}"]=1
        history_total_integer=$((history_total_integer + count_string))
        allowed_integer="${baseline_count_integer_map[${path_string}]:-0}"

        if [[ ${count_string} -gt ${allowed_integer} ]]; then
            println "  history  ${path_string}: ${count_string} history clause(s) in comments, the baseline allows ${allowed_integer} — state the present contract and leave the story to the CHANGELOG"
            over_count_integer=$((over_count_integer + 1))
        elif [[ ${count_string} -lt ${allowed_integer} ]]; then
            println "  lower    ${baseline_path_string}:${baseline_line_integer_map[${path_string}]} allows ${allowed_integer} for ${path_string}, which now carries ${count_string} — lower the line"
            under_count_integer=$((under_count_integer + 1))
        fi
    done < <(if [[ 0 -lt $# ]]; then list_history_comment_count "$@"; fi)

    for path_string in "${!baseline_count_integer_map[@]}"; do
        if [[ "" != "${seen_integer_map[${path_string}]:-}" ]]; then
            continue
        fi

        println "  stale    ${baseline_path_string}:${baseline_line_integer_map[${path_string}]} allows history in ${path_string}, which carries none — delete the line"
        under_count_integer=$((under_count_integer + 1))
    done

    info "read the comments of $# file(s) of ${scope_string}: ${history_total_integer} history clause(s) in ${#seen_integer_map[@]} file(s), all within ${baseline_path_string} unless reported above"

    if [[ 0 -lt ${over_count_integer} ]]; then
        error "${over_count_integer} file(s) carry more history in their comments than ${baseline_path_string} allows"
        FAILED_CHECK_COUNT_INTEGER=$((FAILED_CHECK_COUNT_INTEGER + 1))
    fi

    if [[ 0 -lt ${under_count_integer} ]]; then
        error "${under_count_integer} line(s) of ${baseline_path_string} allow more than the file carries: lower or delete them, so the count only goes down"
        FAILED_CHECK_COUNT_INTEGER=$((FAILED_CHECK_COUNT_INTEGER + 1))
    fi
}

COMMENT_FILE_STRING_LIST=()
while IFS= read -r COMMENT_FILE_STRING; do
    if [[ -f "${COMMENT_FILE_STRING}" ]]; then
        COMMENT_FILE_STRING_LIST+=("${COMMENT_FILE_STRING}")
    fi
done < <(list_repository_path 'v3/*.go' 'integrations/*/v3/*.go' 'v4/*.go' 'integrations/*/v4/*.go')

check_comment_baseline "${COMMENT_BASELINE_PATH_STRING}" "the third and fourth majors" "${COMMENT_FILE_STRING_LIST[@]}"

COMMENT_FROZEN_FILE_STRING_LIST=()
while IFS= read -r COMMENT_FILE_STRING; do
    case "${COMMENT_FILE_STRING}" in
        v3/* | integrations/*/v3/* | v4/* | integrations/*/v4/* | .dev/*) continue ;;
    esac

    if [[ -f "${COMMENT_FILE_STRING}" ]]; then
        COMMENT_FROZEN_FILE_STRING_LIST+=("${COMMENT_FILE_STRING}")
    fi
done < <(list_repository_path '*.go')

check_comment_baseline "${COMMENT_FROZEN_BASELINE_PATH_STRING}" "the first and second majors" "${COMMENT_FROZEN_FILE_STRING_LIST[@]}"

if [[ 0 -lt ${FAILED_CHECK_COUNT_INTEGER} ]]; then
    fail "${FAILED_CHECK_COUNT_INTEGER} check(s) of this band failed, each named above"
fi

success "package documentation agrees with the code of every major outside the ${GAP_COUNT_INTEGER} recorded divergences, and no comment of any major carries more history than ${COMMENT_BASELINE_PATH_STRING} and ${COMMENT_FROZEN_BASELINE_PATH_STRING} allow"
