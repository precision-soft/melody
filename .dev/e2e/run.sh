#!/usr/bin/env bash

set -euo pipefail
IFS=$'\n\t'

SCRIPT_DIRECTORY_STRING="$(cd -P "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

. "${SCRIPT_DIRECTORY_STRING}/common.sh"

acquire_validation_lock

e2e_require_dev_service

e2e_hold_v4_journal_rotation
trap e2e_release_v4_journal_rotation EXIT

section_start "MELODY LIVE E2E HARNESS" "${TAG_VALIDATE}" "e2e"

if ! run_in_dev "${E2E_HARNESS_DIRECTORY_STRING}" "go run ."; then
    section_end "MELODY LIVE E2E HARNESS" "failure" "${TAG_VALIDATE}" "e2e"
    exit 1
fi

section_end "MELODY LIVE E2E HARNESS" "success" "${TAG_VALIDATE}" "e2e"

section_start "MELODY V4 LIBRARY E2E" "${TAG_VALIDATE}" "e2e"

if ! run_in_dev "${E2E_V4_LIBRARY_DIRECTORY_STRING}" "go run ."; then
    section_end "MELODY V4 LIBRARY E2E" "failure" "${TAG_VALIDATE}" "e2e"
    exit 1
fi

section_end "MELODY V4 LIBRARY E2E" "success" "${TAG_VALIDATE}" "e2e"
