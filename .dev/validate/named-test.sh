#!/usr/bin/env bash
set -euo pipefail
IFS=$'\n\t'

# Runs the named tests of one package and fails unless every one of them ran and passed.
#
#   .dev/validate/named-test.sh <package> <test name> [<test name> ...]
#
# `go test -run` answers ok when its pattern matches nothing, and a test gated on a backend variable answers ok
# when it skips, so a renamed test or a lost variable turns a live unit green while it checks nothing. Each name
# has to show its own `--- PASS:` line here. Run from the module root, as `go test` would be; the live lane of
# .dev/validate/all.sh and the live job of .github/workflows/ci.yml call it the same way.

if [[ 2 -gt $# ]]; then
    printf 'usage: named-test.sh <package> <test name> [<test name> ...]\n' >&2
    exit 2
fi

PACKAGE_STRING="${1}"
shift

TEST_NAME_STRING_LIST=("$@")
for TEST_NAME_STRING in "${TEST_NAME_STRING_LIST[@]}"; do
    if [[ ! "${TEST_NAME_STRING}" =~ ^Test[A-Za-z0-9_]*$ ]]; then
        printf 'named-test.sh: %s is not a test name\n' "${TEST_NAME_STRING}" >&2
        exit 2
    fi
done

PATTERN_STRING="^($(IFS='|'; printf '%s' "${TEST_NAME_STRING_LIST[*]}"))\$"

OUTPUT_PATH_STRING="$(mktemp)"
trap 'rm -f "${OUTPUT_PATH_STRING}"' EXIT

EXIT_CODE_INTEGER=0
go test -race -count=1 -v -run "${PATTERN_STRING}" "${PACKAGE_STRING}" 2>&1 | tee "${OUTPUT_PATH_STRING}" || EXIT_CODE_INTEGER=$?

if [[ 0 -ne ${EXIT_CODE_INTEGER} ]]; then
    exit "${EXIT_CODE_INTEGER}"
fi

MISSING_STRING_LIST=()
for TEST_NAME_STRING in "${TEST_NAME_STRING_LIST[@]}"; do
    if ! grep -q -E "^--- PASS: ${TEST_NAME_STRING} \\(" "${OUTPUT_PATH_STRING}"; then
        MISSING_STRING_LIST+=("${TEST_NAME_STRING}")
    fi
done

if [[ 0 -lt ${#MISSING_STRING_LIST[@]} ]]; then
    printf 'named-test.sh: %d named test(s) of %s did not run and pass (skipped, renamed or matched by nothing): %s\n' \
        "${#MISSING_STRING_LIST[@]}" "${PACKAGE_STRING}" "$(IFS=' '; printf '%s' "${MISSING_STRING_LIST[*]}")" >&2
    exit 1
fi

printf 'named-test.sh: %d named test(s) of %s ran and passed\n' "${#TEST_NAME_STRING_LIST[@]}" "${PACKAGE_STRING}"
