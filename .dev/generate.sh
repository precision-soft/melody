#!/usr/bin/env bash
set -euo pipefail
IFS=$'\n\t'

REPOSITORY_ROOT_DIRECTORY_STRING="$(cd -P "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

mkdir -p "${REPOSITORY_ROOT_DIRECTORY_STRING}/.temp"
exec 9>"${REPOSITORY_ROOT_DIRECTORY_STRING}/.temp/generate.lock"
flock 9

for EXAMPLE_RELATIVE_PATH_STRING in v3/.example v4/.example; do
    (cd "${REPOSITORY_ROOT_DIRECTORY_STRING}/${EXAMPLE_RELATIVE_PATH_STRING}" && go generate ./generated)
done
