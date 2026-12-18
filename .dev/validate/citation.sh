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

BASELINE_PATH_STRING=".dev/validate/citation.baseline"

GATED_MAJOR_STRING_LIST=(
    "v1"
    "v2"
    "v3"
    "v4"
)

MAJOR_FILTER_STRING=""
REPORT_BOOLEAN="false"
SAMPLES_BOOLEAN="false"

while [[ 0 -lt $# ]]; do
    if [[ "-h" = "${1}" ]]; then
        println "usage: citation.sh [-h] [--major <vN>] [--report] [--samples]"
        println ""
        println "  -h            show this help and exit"
        println "  --major <vN>  narrow to one major, e.g. v2 (default: every major the tree declares)"
        println "  --report      print the findings without a verdict"
        println "  --samples     also extract the whole-program go blocks and compile them (needs Go)"
        exit 0
    elif [[ "--major" = "${1}" ]]; then
        if [[ "" = "${2-}" ]]; then
            fail "--major needs a value, e.g. --major v2"
        fi
        MAJOR_FILTER_STRING="${2}"
        shift 2
    elif [[ "--report" = "${1}" ]]; then
        REPORT_BOOLEAN="true"
        shift
    elif [[ "--samples" = "${1}" ]]; then
        SAMPLES_BOOLEAN="true"
        shift
    else
        fail "unknown flag: ${1}"
    fi
done

TEMPORARY_DIRECTORY_STRING="$(mktemp -d)"
trap 'rm -rf "${TEMPORARY_DIRECTORY_STRING}"' EXIT

list_repository_path() {
    comm -23 \
        <(git ls-files --cached --others --exclude-standard -- "$@" | sort -u) \
        <(git ls-files --deleted -- "$@" | sort -u)
}

list_declared_major() {
    local GO_MOD_PATH_STRING
    while IFS= read -r GO_MOD_PATH_STRING; do
        local MODULE_PATH_STRING
        MODULE_PATH_STRING="$(awk '/^module / { print $2; exit }' "${GO_MOD_PATH_STRING}")"

        if [[ "github.com/precision-soft/melody" = "${MODULE_PATH_STRING}" ]]; then
            printf 'v1\n'
        elif [[ "${MODULE_PATH_STRING}" =~ ^github\.com/precision-soft/melody/(v[0-9]+)$ ]]; then
            printf '%s\n' "${BASH_REMATCH[1]}"
        fi
    done < <(list_repository_path '*go.mod') | sort -u
}

major_directory_for() {
    local MAJOR_STRING="${1:?}"

    if [[ "v1" = "${MAJOR_STRING}" ]]; then
        printf '.'

        return 0
    fi

    printf '%s' "${MAJOR_STRING}"
}

list_major_source_file() {
    local MAJOR_STRING="${1:?}"

    if [[ "v1" = "${MAJOR_STRING}" ]]; then
        list_repository_path '*.go' \
            | grep -v '_test\.go$' \
            | grep -v '^v[0-9]\+/' \
            | grep -v '^\.dev/' \
            | grep -v '^integrations/[^/]*/v[0-9]\+/' \
            | grep -v '^integrations/[^/]*/[^/]*/v[0-9]\+/'

        return 0
    fi

    {
        list_repository_path "${MAJOR_STRING}/*.go"
        list_repository_path 'integrations/*.go' | grep -E "/${MAJOR_STRING}/"
    } | grep -v '_test\.go$' | sort -u
}

list_major_document() {
    local MAJOR_STRING="${1:?}"
    local MAJOR_DIRECTORY_STRING
    MAJOR_DIRECTORY_STRING="$(major_directory_for "${MAJOR_STRING}")"

    if [[ "." = "${MAJOR_DIRECTORY_STRING}" ]]; then
        list_repository_path '.documentation/*.md' 'README.md' 'CHANGELOG.md' \
            '.example/README.md'
        list_repository_path 'integrations/*.md' \
            | grep -v '^integrations/[^/]*/v[0-9]\+/' \
            | grep -v '^integrations/[^/]*/[^/]*/v[0-9]\+/' \
            | grep -v '^integrations/README\.md$'

        return 0
    fi

    list_repository_path "${MAJOR_DIRECTORY_STRING}/.documentation/*.md" \
        "${MAJOR_DIRECTORY_STRING}/README.md" "${MAJOR_DIRECTORY_STRING}/CHANGELOG.md" \
        "${MAJOR_DIRECTORY_STRING}/.example/README.md"
    list_repository_path 'integrations/*.md' | grep -E "/${MAJOR_STRING}/"
}

DECLARATION_READER_PATH_STRING="${TEMPORARY_DIRECTORY_STRING}/declaration.awk"
cat > "${DECLARATION_READER_PATH_STRING}" <<'DECLARATION_AWK'
FNR == 1 { insideBlock = 0; insideType = 0 }

/^(const|var) \($/ { insideBlock = 1; next }

1 == insideBlock && /^\)/ { insideBlock = 0; next }

1 == insideBlock && 0 != match($0, /^    [A-Z][A-Za-z0-9_]*/) {
    print substr($0, 5, RLENGTH - 4) "\t" FILENAME
    next
}

/^type [A-Za-z_][A-Za-z0-9_]* (interface|struct) \{$/ {
    insideType = 1
    if (0 != match($2, /^[A-Z][A-Za-z0-9_]*$/)) {
        print $2 "\t" FILENAME
    }
    next
}

1 == insideType && /^\}/ { insideType = 0; next }

1 == insideType && 0 != match($0, /^    [A-Z][A-Za-z0-9_]*/) {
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
DECLARATION_AWK

CITATION_READER_PATH_STRING="${TEMPORARY_DIRECTORY_STRING}/citation.awk"
cat > "${CITATION_READER_PATH_STRING}" <<'CITATION_AWK'

function emitToken(token, target,    candidate, previous, count, part, index_, head) {
    candidate = token

    sub(/^(const|func|type|var) /, "", candidate)

    sub(/^\(\*?([A-Za-z][A-Za-z0-9_]*)\)\./, "\\1.", candidate)

    gsub(/\[[^][]*\]/, "", candidate)

    do {
        previous = candidate
        gsub(/\([^()]*\)/, "", candidate)
    } while (candidate != previous)

    sub(/[[:space:]].*$/, "", candidate)

    if (candidate ~ /\//) {
        return
    }

    count = split(candidate, part, ".")
    if (0 == count) {
        return
    }

    head = ""
    index_ = 1
    if (part[1] ~ /^[a-z]/) {
        head = part[1]
        index_ = 2
    }

    for (; index_ <= count; index_++) {
        if ("" != head) {
            emitName("qualified", part[index_], target, head)
        } else {
            emitName("plain", part[index_], target, "")
        }
    }
}

function emitName(kind, name, target, qualifier) {
    if (0 == match(name, /^[A-Z][A-Za-z0-9_]*$/)) {
        return
    }

    print kind "\t" name "\t" target "\t" qualifier "\t" anchorIdentity
}

function openBracketFor(text, closePosition,    position, depth, character) {
    depth = 0

    for (position = closePosition; 1 <= position; position--) {
        character = substr(text, position, 1)

        if ("]" == character) {
            depth++
        } else if ("[" == character) {
            depth--

            if (0 == depth) {
                return position
            }
        }
    }

    return 0
}

function insideCode(text, position,    index_, count) {
    count = 0

    for (index_ = 1; index_ < position; index_++) {
        if ("`" == substr(text, index_, 1)) {
            count++
        }
    }

    return (1 == count % 2)
}

/^[[:space:]]*```/ { insideFence = 1 - insideFence; next }

1 == insideFence { next }

{
    line = $0
    scanFrom = 1

    while (0 != (closePosition = index(substr(line, scanFrom), "](")) ) {
        closePosition = closePosition + scanFrom - 1

        if (1 == insideCode(line, closePosition)) {
            scanFrom = closePosition + 2

            continue
        }

        openPosition = openBracketFor(line, closePosition)
        if (0 == openPosition) {
            scanFrom = closePosition + 2

            continue
        }

        targetEnd = index(substr(line, closePosition + 2), ")")
        if (0 == targetEnd) {
            scanFrom = closePosition + 2

            continue
        }
        targetEnd = targetEnd + closePosition + 1

        linkText = substr(line, openPosition + 1, closePosition - openPosition - 1)
        linkTarget = substr(line, closePosition + 2, targetEnd - closePosition - 2)
        sub(/#.*$/, "", linkTarget)

        scanFrom = targetEnd + 1
        anchorOrdinal++
        anchorIdentity = NR ":" anchorOrdinal

        print "link\t\t" linkTarget "\t\t" anchorIdentity

        while (0 != match(linkText, /`[^`]+`/)) {
            tokenStart = RSTART
            tokenLength = RLENGTH
            token = substr(linkText, tokenStart + 1, tokenLength - 2)
            linkText = substr(linkText, tokenStart + tokenLength)
            emitToken(token, linkTarget)
        }
    }

    line = $0
    anchorIdentity = ""
    while (0 != match(line, /`[^`]+`/)) {
        tokenStart = RSTART
        tokenLength = RLENGTH
        token = substr(line, tokenStart + 1, tokenLength - 2)
        line = substr(line, tokenStart + tokenLength)
        emitToken(token, "")
    }
}
CITATION_AWK

JOIN_PATH_STRING="${TEMPORARY_DIRECTORY_STRING}/join.awk"
cat > "${JOIN_PATH_STRING}" <<'JOIN_AWK'
function normalizePath(path,    part, count, stack, depth, index_, result) {
    count = split(path, part, "/")
    depth = 0

    for (index_ = 1; index_ <= count; index_++) {
        if ("" == part[index_] || "." == part[index_]) {
            continue
        }

        if (".." == part[index_]) {
            if (0 < depth) {
                depth--
            }

            continue
        }

        stack[++depth] = part[index_]
    }

    result = ""
    for (index_ = 1; index_ <= depth; index_++) {
        result = result (1 == index_ ? "" : "/") stack[index_]
    }

    return result
}

BEGIN { FS = "\t"; OFS = "\t" }

"declaration" == mode { declaredInMajor[$1] = 1; next }

"previous" == mode { declaredInPreviousMajor[$1] = 1; next }

"global" == mode { declaredInFile[$1 "\t" $2] = 1; next }

"package" == mode { melodyPackage[$1] = 1; next }

{
    kind = $1
    symbol = $2
    target = $3
    qualifier = $4
    anchor = $5
    document = $6
    directory = $7

    if ("link" == kind) {
        if ("" == target || target ~ /^[a-z]+:/ || target ~ /^#/) {
            next
        }

        resolved = normalizePath(directory "/" target)
        linkSeen[resolved] = linkSeen[resolved] " " document

        next
    }

    if ("" != target && target ~ /\.go$/) {
        resolved = normalizePath(directory "/" target)
        anchorKey = document "\t" anchor

        anchorFile[anchorKey] = resolved
        anchorDocument[anchorKey] = document
        if ("" == anchorSymbol[anchorKey]) {
            anchorSymbol[anchorKey] = symbol
        } else if (anchorSymbol[anchorKey] !~ ("(^|/)" symbol "(/|$)")) {
            anchorSymbol[anchorKey] = anchorSymbol[anchorKey] "/" symbol
        }

        if (1 == declaredInFile[symbol "\t" resolved]) {
            anchorSatisfied[anchorKey] = 1
        }

        next
    }

    if ("qualified" == kind) {
        if (1 != melodyPackage[qualifier]) {
            next
        }

        key = document ":" qualifier "." symbol
        qualifiedTotal[key] = 1
        qualifiedDocument[key] = document

        if (1 == declaredInMajor[symbol]) {
            qualifiedSatisfied[key] = 1
        } else if (1 == declaredInPreviousMajor[symbol] && document ~ /(^|\/)(UPGRADE|CHANGELOG)\.md$/) {
            qualifiedSatisfied[key] = 1
        }
    }
}

END {
    for (key in qualifiedTotal) {
        countQualified++
        if (1 != qualifiedSatisfied[key]) {
            print "finding", "symbol", key, qualifiedDocument[key]
        }
    }

    for (key in anchorFile) {
        countLinked++
        if (1 != anchorSatisfied[key]) {
            print "finding", "linked", anchorSymbol[key] " -> " anchorFile[key], anchorDocument[key]
        }
    }

    for (resolved in linkSeen) {
        countLink++
        print "link-target", resolved, linkSeen[resolved], ""
    }

    print "count", countQualified + 0, countLinked + 0, countLink + 0
}
JOIN_AWK

FINDING_PATH_STRING="${TEMPORARY_DIRECTORY_STRING}/finding"
: > "${FINDING_PATH_STRING}"

record_finding() {
    local MAJOR_STRING="${1:?}"
    local DIMENSION_STRING="${2:?}"
    local KEY_STRING="${3:?}"

    printf '%s\t%s\t%s\n' "${MAJOR_STRING}" "${DIMENSION_STRING}" "${KEY_STRING}" >> "${FINDING_PATH_STRING}"
}

MAJOR_STRING_LIST=()
while IFS= read -r MAJOR_STRING; do
    if [[ "" != "${MAJOR_FILTER_STRING}" && "${MAJOR_FILTER_STRING}" != "${MAJOR_STRING}" ]]; then
        continue
    fi

    MAJOR_STRING_LIST+=("${MAJOR_STRING}")
done < <(list_declared_major)

if [[ 0 -eq ${#MAJOR_STRING_LIST[@]} ]]; then
    fail "no major was discovered${MAJOR_FILTER_STRING:+ for the filter ${MAJOR_FILTER_STRING}}, so there is nothing to check and a green run would mean nothing"
fi

GLOBAL_DECLARATION_PATH_STRING="${TEMPORARY_DIRECTORY_STRING}/declaration.global"
list_repository_path '*.go' | grep -v '_test\.go$' | grep -v '^\.dev/' \
    | xargs awk -f "${DECLARATION_READER_PATH_STRING}" | sort -u > "${GLOBAL_DECLARATION_PATH_STRING}"

if [[ 0 -eq "$(wc -l < "${GLOBAL_DECLARATION_PATH_STRING}")" ]]; then
    fail "the tree declares no symbol the reader can see, which is the reader being broken rather than the tree being empty — NO VERDICT was produced"
fi

QUALIFIED_COUNT_INTEGER=0
LINKED_COUNT_INTEGER=0
LINK_COUNT_INTEGER=0
DOCUMENT_COUNT_INTEGER=0
SAMPLE_COUNT_INTEGER=0
SAMPLE_FAILURE_COUNT_INTEGER=0
SAMPLE_COMPILED_COUNT_INTEGER=0
declare -A SAMPLE_OUTPUT_STRING_MAP=()

for MAJOR_STRING in "${MAJOR_STRING_LIST[@]}"; do
    MAJOR_SOURCE_PATH_STRING="${TEMPORARY_DIRECTORY_STRING}/source.${MAJOR_STRING}"
    list_major_source_file "${MAJOR_STRING}" > "${MAJOR_SOURCE_PATH_STRING}"

    MAJOR_DOCUMENT_PATH_STRING="${TEMPORARY_DIRECTORY_STRING}/document.${MAJOR_STRING}"
    list_major_document "${MAJOR_STRING}" > "${MAJOR_DOCUMENT_PATH_STRING}"

    SOURCE_FILE_COUNT_INTEGER="$(wc -l < "${MAJOR_SOURCE_PATH_STRING}")"
    DOCUMENT_FILE_COUNT_INTEGER="$(wc -l < "${MAJOR_DOCUMENT_PATH_STRING}")"

    if [[ 0 -eq ${SOURCE_FILE_COUNT_INTEGER} ]]; then
        fail "${MAJOR_STRING} yielded no source file, so every citation would read as undeclared and NO VERDICT was produced"
    fi

    if [[ 0 -eq ${DOCUMENT_FILE_COUNT_INTEGER} ]]; then
        fail "${MAJOR_STRING} yielded no document, so the run would be green having read nothing and NO VERDICT was produced"
    fi

    DECLARATION_PATH_STRING="${TEMPORARY_DIRECTORY_STRING}/declaration.${MAJOR_STRING}"
    xargs awk -f "${DECLARATION_READER_PATH_STRING}" < "${MAJOR_SOURCE_PATH_STRING}" | sort -u > "${DECLARATION_PATH_STRING}"

    if [[ 0 -eq "$(wc -l < "${DECLARATION_PATH_STRING}")" ]]; then
        fail "${MAJOR_STRING} declares no symbol the reader can see, which is the reader being broken rather than the tree being empty — NO VERDICT was produced"
    fi

    PREVIOUS_DECLARATION_PATH_STRING="${TEMPORARY_DIRECTORY_STRING}/declaration.previous.${MAJOR_STRING}"
    : > "${PREVIOUS_DECLARATION_PATH_STRING}"
    MAJOR_NUMBER_INTEGER="${MAJOR_STRING#v}"
    if [[ 1 -lt ${MAJOR_NUMBER_INTEGER} ]]; then
        list_major_source_file "v$((MAJOR_NUMBER_INTEGER - 1))" \
            | xargs awk -f "${DECLARATION_READER_PATH_STRING}" | sort -u > "${PREVIOUS_DECLARATION_PATH_STRING}"

        if [[ 0 -eq "$(wc -l < "${PREVIOUS_DECLARATION_PATH_STRING}")" ]]; then
            fail "the major before ${MAJOR_STRING} declares no symbol the reader can see, so its upgrade guide would be judged against nothing — NO VERDICT was produced"
        fi
    fi

    PACKAGE_PATH_STRING="${TEMPORARY_DIRECTORY_STRING}/package.${MAJOR_STRING}"
    grep -v -E '(^|/)\.example/' "${MAJOR_SOURCE_PATH_STRING}" \
        | xargs awk '/^package / { print $2; nextfile }' \
        | sed 's/_test$//' | sort -u > "${PACKAGE_PATH_STRING}"

    CITATION_PATH_STRING="${TEMPORARY_DIRECTORY_STRING}/citation.${MAJOR_STRING}"
    : > "${CITATION_PATH_STRING}"

    while IFS= read -r DOCUMENT_PATH_STRING; do
        DOCUMENT_DIRECTORY_STRING="$(dirname "${DOCUMENT_PATH_STRING}")"

        awk -f "${CITATION_READER_PATH_STRING}" "${DOCUMENT_PATH_STRING}" \
            | awk -F'\t' -v document="${DOCUMENT_PATH_STRING}" -v directory="${DOCUMENT_DIRECTORY_STRING}" \
                '{ print $0 "\t" document "\t" directory }' >> "${CITATION_PATH_STRING}"
    done < "${MAJOR_DOCUMENT_PATH_STRING}"

    RESULT_PATH_STRING="${TEMPORARY_DIRECTORY_STRING}/result.${MAJOR_STRING}"
    awk -f "${JOIN_PATH_STRING}" \
        mode=declaration "${DECLARATION_PATH_STRING}" \
        mode=previous "${PREVIOUS_DECLARATION_PATH_STRING}" \
        mode=global "${GLOBAL_DECLARATION_PATH_STRING}" \
        mode=package "${PACKAGE_PATH_STRING}" \
        mode=citation "${CITATION_PATH_STRING}" > "${RESULT_PATH_STRING}"

    while IFS=$'\t' read -r RESULT_KIND_STRING RESULT_FIRST_STRING RESULT_SECOND_STRING RESULT_THIRD_STRING; do
        if [[ "count" = "${RESULT_KIND_STRING}" ]]; then
            QUALIFIED_COUNT_INTEGER=$((QUALIFIED_COUNT_INTEGER + RESULT_FIRST_STRING))
            LINKED_COUNT_INTEGER=$((LINKED_COUNT_INTEGER + RESULT_SECOND_STRING))
            LINK_COUNT_INTEGER=$((LINK_COUNT_INTEGER + RESULT_THIRD_STRING))

            continue
        fi

        if [[ "finding" = "${RESULT_KIND_STRING}" ]]; then
            record_finding "${MAJOR_STRING}" "${RESULT_FIRST_STRING}" "${RESULT_SECOND_STRING}"

            continue
        fi

        if [[ "link-target" = "${RESULT_KIND_STRING}" ]]; then
            if [[ ! -e "${RESULT_FIRST_STRING}" ]]; then
                record_finding "${MAJOR_STRING}" "link" "${RESULT_FIRST_STRING}"
            fi
        fi
    done < "${RESULT_PATH_STRING}"

    DOCUMENT_COUNT_INTEGER=$((DOCUMENT_COUNT_INTEGER + DOCUMENT_FILE_COUNT_INTEGER))
done

module_directory_for_document() {
    local DOCUMENT_PATH_STRING="${1:?}"
    local DIRECTORY_STRING
    DIRECTORY_STRING="$(dirname "${DOCUMENT_PATH_STRING}")"

    while [[ "." != "${DIRECTORY_STRING}" && "/" != "${DIRECTORY_STRING}" ]]; do
        if [[ -f "${DIRECTORY_STRING}/go.mod" ]]; then
            printf '%s' "${DIRECTORY_STRING}"

            return 0
        fi

        DIRECTORY_STRING="$(dirname "${DIRECTORY_STRING}")"
    done

    printf '.'
}

run_sample_pass() {
    local MAJOR_STRING="${1:?}"

    local WHOLE_COUNT_INTEGER=0
    local FRAGMENT_COUNT_INTEGER=0

    local DOCUMENT_PATH_STRING
    while IFS= read -r DOCUMENT_PATH_STRING; do
        local MODULE_DIRECTORY_STRING
        MODULE_DIRECTORY_STRING="$(module_directory_for_document "${DOCUMENT_PATH_STRING}")"

        local BLOCK_ORDINAL_INTEGER BLOCK_KIND_STRING BLOCK_BODY_PATH_STRING
        while IFS=$'\t' read -r BLOCK_ORDINAL_INTEGER BLOCK_KIND_STRING BLOCK_BODY_PATH_STRING; do
            if [[ "fragment" = "${BLOCK_KIND_STRING}" ]]; then
                FRAGMENT_COUNT_INTEGER=$((FRAGMENT_COUNT_INTEGER + 1))

                continue
            fi

            WHOLE_COUNT_INTEGER=$((WHOLE_COUNT_INTEGER + 1))
            SAMPLE_COUNT_INTEGER=$((SAMPLE_COUNT_INTEGER + 1))

            local SAMPLE_RELATIVE_STRING=".temp/citation-sample/block${BLOCK_ORDINAL_INTEGER}"
            local SAMPLE_DIRECTORY_STRING="${MODULE_DIRECTORY_STRING}/${SAMPLE_RELATIVE_STRING}"

            rm -rf "${SAMPLE_DIRECTORY_STRING}"
            mkdir -p "${SAMPLE_DIRECTORY_STRING}"
            sed 's/^package [A-Za-z_][A-Za-z0-9_]*$/package citationsample/' "${BLOCK_BODY_PATH_STRING}" \
                > "${SAMPLE_DIRECTORY_STRING}/sample.go"

            local BUILD_OUTPUT_STRING
            if BUILD_OUTPUT_STRING="$( cd "${MODULE_DIRECTORY_STRING}" && go build -o /dev/null "./${SAMPLE_RELATIVE_STRING}" 2>&1 )"; then
                SAMPLE_COMPILED_COUNT_INTEGER=$((SAMPLE_COMPILED_COUNT_INTEGER + 1))
            else
                record_finding "${MAJOR_STRING}" "sample" "${DOCUMENT_PATH_STRING} block ${BLOCK_ORDINAL_INTEGER}"
                SAMPLE_OUTPUT_STRING_MAP["${DOCUMENT_PATH_STRING} block ${BLOCK_ORDINAL_INTEGER}"]="${BUILD_OUTPUT_STRING}"
            fi

            rm -rf "${MODULE_DIRECTORY_STRING}/.temp/citation-sample"
        done < <(
            awk -v out="${TEMPORARY_DIRECTORY_STRING}" '
                /^[[:space:]]*```go$/ { inside = 1; ordinal++; body = ""; first = ""; hasImport = 0; next }

                1 == inside && /^[[:space:]]*```/ {
                    inside = 0

                    if (first !~ /^package / || 0 == hasImport) {
                        print ordinal "\tfragment\t"

                        next
                    }

                    path = out "/block" ordinal ".go"
                    printf "%s", body > path
                    close(path)
                    print ordinal "\twhole\t" path

                    next
                }

                1 == inside {
                    body = body $0 "\n"
                    if ("" == first && $0 !~ /^[[:space:]]*$/) {
                        first = $0
                    }
                    if ($0 ~ /^import[ (]/) {
                        hasImport = 1
                    }
                }
            ' "${DOCUMENT_PATH_STRING}"
        )
    done < "${TEMPORARY_DIRECTORY_STRING}/document.${MAJOR_STRING}"

    info "${MAJOR_STRING}: ${WHOLE_COUNT_INTEGER} whole-program sample(s) type-checked, ${FRAGMENT_COUNT_INTEGER} fragment(s) skipped as prose"
}

if [[ "true" = "${SAMPLES_BOOLEAN}" ]]; then
    if ! command -v go > /dev/null 2>&1; then
        fail "--samples needs a Go toolchain and none is on the path, so the pass would be skipped silently"
    fi

    for MAJOR_STRING in "${MAJOR_STRING_LIST[@]}"; do
        run_sample_pass "${MAJOR_STRING}"
    done

    if [[ 0 -eq ${SAMPLE_COUNT_INTEGER} ]]; then
        fail "--samples type-checked nothing, which is the extractor being broken rather than the documents carrying no code — NO VERDICT was produced"
    fi

    if [[ 0 -eq ${SAMPLE_COMPILED_COUNT_INTEGER} ]]; then
        fail "not one of the ${SAMPLE_COUNT_INTEGER} sample(s) compiled, which is this pass being broken rather than every document being wrong — NO VERDICT was produced"
    fi

    SAMPLE_FAILURE_COUNT_INTEGER=$((SAMPLE_COUNT_INTEGER - SAMPLE_COMPILED_COUNT_INTEGER))

    info "${SAMPLE_COUNT_INTEGER} sample(s) type-checked, ${SAMPLE_COMPILED_COUNT_INTEGER} compiled, ${SAMPLE_FAILURE_COUNT_INTEGER} broken"
fi

info "${DOCUMENT_COUNT_INTEGER} document(s) across ${#MAJOR_STRING_LIST[@]} major(s): ${QUALIFIED_COUNT_INTEGER} qualified citation(s), ${LINKED_COUNT_INTEGER} linked citation(s), ${LINK_COUNT_INTEGER} link target(s)"

if [[ 0 -eq ${QUALIFIED_COUNT_INTEGER} || 0 -eq ${LINKED_COUNT_INTEGER} ]]; then
    fail "the reader found no citation to check, which is the reader being broken rather than the documents being clean — NO VERDICT was produced"
fi

FINDING_COUNT_INTEGER="$(wc -l < "${FINDING_PATH_STRING}")"

if [[ "true" = "${REPORT_BOOLEAN}" ]]; then
    while IFS=$'\t' read -r FINDING_MAJOR_STRING FINDING_DIMENSION_STRING FINDING_KEY_STRING; do
        if [[ "" = "${FINDING_MAJOR_STRING}" ]]; then
            continue
        fi

        println "  finding  ${FINDING_DIMENSION_STRING}  ${FINDING_MAJOR_STRING}: ${FINDING_KEY_STRING}"
    done < <(sort "${FINDING_PATH_STRING}")

    warning "report only: ${FINDING_COUNT_INTEGER} finding(s) printed and NO VERDICT was produced"

    exit 0
fi

if [[ ! -f "${BASELINE_PATH_STRING}" ]]; then
    fail "the baseline is missing: ${BASELINE_PATH_STRING}. Without it every recorded citation reads as new, so restore it rather than let the run invent a verdict"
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

declare -A DISCOVERED_MAJOR_BOOLEAN_MAP=()
for MAJOR_STRING in "${MAJOR_STRING_LIST[@]}"; do
    DISCOVERED_MAJOR_BOOLEAN_MAP["${MAJOR_STRING}"]="true"
done

BASELINE_LINE_NUMBER_INTEGER=0
BROKEN_COUNT_INTEGER=0

while IFS= read -r BASELINE_LINE_STRING || [[ "" != "${BASELINE_LINE_STRING}" ]]; do
    BASELINE_LINE_NUMBER_INTEGER=$((BASELINE_LINE_NUMBER_INTEGER + 1))

    if [[ "" = "${BASELINE_LINE_STRING// /}" ]]; then
        continue
    fi

    case "${BASELINE_LINE_STRING}" in \#*) continue ;; esac

    IFS='~' read -r ROW_MAJOR_STRING ROW_DIMENSION_STRING ROW_KEY_STRING ROW_REASON_STRING <<< "${BASELINE_LINE_STRING}"

    ROW_MAJOR_STRING="$(trim_field "${ROW_MAJOR_STRING}")"
    ROW_DIMENSION_STRING="$(trim_field "${ROW_DIMENSION_STRING}")"
    ROW_KEY_STRING="$(trim_field "${ROW_KEY_STRING}")"
    ROW_REASON_STRING="$(trim_field "${ROW_REASON_STRING}")"

    if [[ "" = "${ROW_MAJOR_STRING}" || "" = "${ROW_DIMENSION_STRING}" || "" = "${ROW_KEY_STRING}" || "" = "${ROW_REASON_STRING}" ]]; then
        println "  broken   ${BASELINE_PATH_STRING}:${BASELINE_LINE_NUMBER_INTEGER} does not split into major ~ dimension ~ key ~ reason"
        BROKEN_COUNT_INTEGER=$((BROKEN_COUNT_INTEGER + 1))
        continue
    fi

    if [[ "true" != "${DISCOVERED_MAJOR_BOOLEAN_MAP[${ROW_MAJOR_STRING}]:-false}" ]]; then
        continue
    fi

    if [[ "${ROW_KEY_STRING}" == *"*"* ]]; then
        println "  broken   ${BASELINE_PATH_STRING}:${BASELINE_LINE_NUMBER_INTEGER} carries a wildcard, which would silently grow to cover the next citation: write one line per fact"
        BROKEN_COUNT_INTEGER=$((BROKEN_COUNT_INTEGER + 1))
        continue
    fi

    BASELINE_KEY_STRING="${ROW_MAJOR_STRING}"$'\t'"${ROW_DIMENSION_STRING}"$'\t'"${ROW_KEY_STRING}"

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

is_gated_major() {
    local MAJOR_STRING="${1:?}"

    local GATED_MAJOR_STRING
    for GATED_MAJOR_STRING in "${GATED_MAJOR_STRING_LIST[@]}"; do
        if [[ "${GATED_MAJOR_STRING}" = "${MAJOR_STRING}" ]]; then
            return 0
        fi
    done

    return 1
}

while IFS= read -r FINDING_LINE_STRING; do
    if [[ "" = "${FINDING_LINE_STRING}" ]]; then
        continue
    fi

    FINDING_MAJOR_STRING="${FINDING_LINE_STRING%%$'\t'*}"

    if [[ "" != "${BASELINE_LINE_INTEGER_MAP[${FINDING_LINE_STRING}]:-}" ]]; then
        BASELINE_CONSUMED_INTEGER_MAP["${FINDING_LINE_STRING}"]=$((BASELINE_CONSUMED_INTEGER_MAP[${FINDING_LINE_STRING}] + 1))
        RECORDED_COUNT_INTEGER=$((RECORDED_COUNT_INTEGER + 1))
        continue
    fi

    FINDING_REMAINDER_STRING="${FINDING_LINE_STRING#*$'\t'}"
    FINDING_DIMENSION_STRING="${FINDING_REMAINDER_STRING%%$'\t'*}"
    FINDING_KEY_STRING="${FINDING_REMAINDER_STRING#*$'\t'}"

    if ! is_gated_major "${FINDING_MAJOR_STRING}" && [[ "link" != "${FINDING_DIMENSION_STRING}" ]]; then
        UNGATED_COUNT_INTEGER=$((UNGATED_COUNT_INTEGER + 1))
        continue
    fi

    println "  unrecorded ${FINDING_DIMENSION_STRING}  ${FINDING_MAJOR_STRING}: ${FINDING_KEY_STRING}"
    if [[ "sample" = "${FINDING_DIMENSION_STRING}" ]]; then
        printf '%s\n' "${SAMPLE_OUTPUT_STRING_MAP[${FINDING_KEY_STRING}]:-}" | sed 's/^/             /'
    fi
    UNRECORDED_COUNT_INTEGER=$((UNRECORDED_COUNT_INTEGER + 1))
done < <(sort -u "${FINDING_PATH_STRING}")

STALE_COUNT_INTEGER=0
for BASELINE_KEY_STRING in "${!BASELINE_CONSUMED_INTEGER_MAP[@]}"; do
    if [[ "${BASELINE_KEY_STRING}" == *$'\t'"sample"$'\t'* && "true" != "${SAMPLES_BOOLEAN}" ]]; then
        continue
    fi

    if [[ 0 -eq ${BASELINE_CONSUMED_INTEGER_MAP[${BASELINE_KEY_STRING}]} ]]; then
        println "  stale    ${BASELINE_PATH_STRING}:${BASELINE_LINE_INTEGER_MAP[${BASELINE_KEY_STRING}]} excuses a citation that no longer needs excusing — delete the line (${BASELINE_REASON_STRING_MAP[${BASELINE_KEY_STRING}]})"
        STALE_COUNT_INTEGER=$((STALE_COUNT_INTEGER + 1))
    fi
done

info "${FINDING_COUNT_INTEGER} finding(s): ${RECORDED_COUNT_INTEGER} recorded in the baseline, ${UNRECORDED_COUNT_INTEGER} not, ${UNGATED_COUNT_INTEGER} on a major this band does not gate"

if [[ 0 -lt ${BROKEN_COUNT_INTEGER} ]]; then
    fail "${BROKEN_COUNT_INTEGER} baseline row(s) cannot be read, so the run abandons rather than conclude anything from a list it does not understand"
fi

if [[ 0 -lt ${UNRECORDED_COUNT_INTEGER} || 0 -lt ${STALE_COUNT_INTEGER} ]]; then
    fail "${UNRECORDED_COUNT_INTEGER} unrecorded finding(s) and ${STALE_COUNT_INTEGER} stale baseline entr(ies)"
fi

success "every citation the documents make resolves in the major that makes it"
