#!/usr/bin/env bash
set -euo pipefail
IFS=$'\n\t'

VALIDATE_DIRECTORY_STRING="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
SKIP_LIST_PATH_STRING="${MELODY_LIVE_SKIP_LIST:-${VALIDATE_DIRECTORY_STRING}/live-skip.baseline}"

OUTPUT_PATH_STRING="$(mktemp)"
trap 'rm -f "${OUTPUT_PATH_STRING}"' EXIT

EXIT_CODE_INTEGER=0
go test -race -count=1 -v ./... > "${OUTPUT_PATH_STRING}" 2>&1 || EXIT_CODE_INTEGER=$?

if [[ 0 -ne ${EXIT_CODE_INTEGER} ]]; then
    grep -v -E '^=== |--- PASS: [^ ]+ \([0-9.]+s\)$' "${OUTPUT_PATH_STRING}" || true
    exit "${EXIT_CODE_INTEGER}"
fi

grep -E '^(ok|\?)[[:space:]]' "${OUTPUT_PATH_STRING}" || true

PASSED_INTEGER="$(grep -c -E -- '--- PASS: [^ ]+ \([0-9.]+s\)$' "${OUTPUT_PATH_STRING}" || true)"
SKIPPED_INTEGER=0
UNLISTED_STRING_LIST=()

while IFS= read -r TEST_NAME_STRING; do
    SKIPPED_INTEGER=$((SKIPPED_INTEGER + 1))
    if ! grep -q -E "^${TEST_NAME_STRING%%/*}[[:space:]]+[^[:space:]]" "${SKIP_LIST_PATH_STRING}"; then
        UNLISTED_STRING_LIST+=("${TEST_NAME_STRING}")
    fi
done < <(sed -n -E 's/^.*--- SKIP: ([^ ]+) \([0-9.]+s\)$/\1/p' "${OUTPUT_PATH_STRING}")

EMPTY_PACKAGE_STRING="$(awk '
    /--- PASS: [^ ]+ \([0-9.]+s\)$/ { passed++ }
    /^ok[[:space:]]/ { if (0 == passed && $0 !~ /\[no tests to run\]$/) { print "  " $2 } passed = 0 }
' "${OUTPUT_PATH_STRING}")"

if [[ "" != "${EMPTY_PACKAGE_STRING}" ]]; then
    printf 'live-suite.sh: no test passed in a package that has tests, so its run proved nothing:\n%s\n' "${EMPTY_PACKAGE_STRING}" >&2
    exit 1
fi

if [[ 0 -lt ${#UNLISTED_STRING_LIST[@]} ]]; then
    printf 'live-suite.sh: %d test(s) skipped with every backend up and not listed with a reason in live-skip.baseline:\n' "${#UNLISTED_STRING_LIST[@]}" >&2
    printf '  %s\n' "${UNLISTED_STRING_LIST[@]}" >&2
    exit 1
fi

if [[ 0 -eq ${PASSED_INTEGER} ]]; then
    printf 'live-suite.sh: this module has no test\n'
    exit 0
fi

printf 'live-suite.sh: %d passed, %d skipped, each skip listed with its reason\n' "${PASSED_INTEGER}" "${SKIPPED_INTEGER}"
