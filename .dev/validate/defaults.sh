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

DRAFT_ARGUMENT_STRING=""
if [[ "--draft" = "${1-}" ]]; then
    DRAFT_ARGUMENT_STRING="-draft"
elif [[ "" != "${1-}" ]]; then
    fail "unknown flag: ${1} (the band takes --draft or nothing)"
fi

SERVICE_NAME_STRING="dev"

acquire_validation_lock

require_docker
require_docker_daemon
ensure_service_running "${SERVICE_NAME_STRING}"

if [[ ! -f "${REPOSITORY_ROOT_DIRECTORY_STRING}/v4/.documentation/DEFAULTS.md" ]]; then
    fail "the inventory v4/.documentation/DEFAULTS.md does not exist — the band checks the code against it"
fi
if [[ ! -f "${REPOSITORY_ROOT_DIRECTORY_STRING}/.dev/validate/defaults.not-doors" ]]; then
    fail "the not-doors file .dev/validate/defaults.not-doors does not exist — it writes off, with a reason, each door candidate that turns nothing off"
fi
if [[ ! -f "${REPOSITORY_ROOT_DIRECTORY_STRING}/.dev/validate/defaults.wide-fields" ]]; then
    fail "the wide-fields file .dev/validate/defaults.wide-fields does not exist — it writes off, with a reason, each function, string, string list, TLS or interface field of a configuration that turns nothing off"
fi
if [[ ! -f "${REPOSITORY_ROOT_DIRECTORY_STRING}/.dev/validate/defaults.baseline" ]]; then
    fail "the baseline .dev/validate/defaults.baseline does not exist — an empty file is the baseline of a tree with nothing held"
fi

MODULE_LIST=("v4")
while IFS= read -r GO_MOD_PATH_STRING; do
    if [[ "" = "${GO_MOD_PATH_STRING}" ]]; then
        continue
    fi
    MODULE_LIST+=("$(dirname "${GO_MOD_PATH_STRING}")")
done < <(find integrations -path '*/.example' -prune -o -path '*/v4/go.mod' -print | sort)

if [[ 2 -gt "${#MODULE_LIST[@]}" ]]; then
    fail "no integration v4 module was found — a band over the framework alone would vouch for modules it never read"
fi

info "defaults inventory: ${#MODULE_LIST[@]} v4-line module(s)"

EXIT_CODE_INTEGER="0"
docker_compose_no_log exec -T "${SERVICE_NAME_STRING}" sh -s -- "${DRAFT_ARGUMENT_STRING}" "${MODULE_LIST[@]}" <<'CONTAINER_SCRIPT' || EXIT_CODE_INTEGER=$?
set -u
DRAFT_ARGUMENT="${1}"
shift
TOOL_BINARY="/tmp/melody-defaults"
BUILD_OUTPUT="$(cd /app/.dev/validate/typecheck && GOWORK=off go build -o "${TOOL_BINARY}" ./defaults 2>&1)"
if [ 0 -ne $? ]; then
    printf '%s\n' "${BUILD_OUTPUT}" >&2
    printf 'the defaults reader under .dev/validate/typecheck/defaults did not build\n' >&2
    exit 2
fi
cd /app
if [ -n "${DRAFT_ARGUMENT}" ]; then
    exec "${TOOL_BINARY}" "${DRAFT_ARGUMENT}" "$@"
fi
exec "${TOOL_BINARY}" "$@"
CONTAINER_SCRIPT

if [[ -n "${DRAFT_ARGUMENT_STRING}" ]]; then
    exit "${EXIT_CODE_INTEGER}"
fi

if [[ 0 -ne "${EXIT_CODE_INTEGER}" ]]; then
    fail "v4/.documentation/DEFAULTS.md and the code disagree (above) — write the row, repair the anchor, or hold the failure in .dev/validate/defaults.baseline with its reason"
fi

success "defaults inventory: every default has its row, every row its anchor"
