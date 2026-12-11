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

MODE_STRING="tidy"
if [[ "" = "${1-}" ]]; then
    :
elif [[ "-h" = "${1-}" ]]; then
    println "usage: mod.sh [-h] [--tidy | --download | --download-and-tidy]"
    println ""
    println "  -h                   show this help and exit"
    println "  --tidy               run go mod tidy on all modules (default)"
    println "  --download           run go mod download on all modules"
    println "  --download-and-tidy  run go mod download then tidy on all modules"
    exit 0
elif [[ "--download" = "${1-}" ]]; then
    MODE_STRING="download"
elif [[ "--tidy" = "${1-}" ]]; then
    MODE_STRING="tidy"
elif [[ "--download-and-tidy" = "${1-}" ]]; then
    MODE_STRING="download-and-tidy"
else
    fail "unknown flag: ${1}"
fi

SERVICE_NAME_STRING="dev"

acquire_validation_lock

require_docker
require_docker_daemon

if ! docker_compose_service_exists "${SERVICE_NAME_STRING}"; then
    fail "missing docker compose service: ${SERVICE_NAME_STRING}"
fi

ensure_service_running "${SERVICE_NAME_STRING}"

CONTAINER_ROOT_PATH="/app"

container_path_for() {
    local HOST_DIRECTORY_STRING="${1:?}"

    local RELATIVE_PATH_STRING="${HOST_DIRECTORY_STRING#${REPOSITORY_ROOT_DIRECTORY_STRING}}"
    if [[ "" = "${RELATIVE_PATH_STRING}" || "/" = "${RELATIVE_PATH_STRING}" ]]; then
        printf '%s' "${CONTAINER_ROOT_PATH}"
        return 0
    fi

    printf '%s%s' "${CONTAINER_ROOT_PATH}" "${RELATIVE_PATH_STRING}"
}

get_versioned_module_directory_list() {
    local CANDIDATE_DIR_STRING
    for CANDIDATE_DIR_STRING in "${REPOSITORY_ROOT_DIRECTORY_STRING}"/v[0-9]*/; do
        CANDIDATE_DIR_STRING="${CANDIDATE_DIR_STRING%/}"
        if [[ -f "${CANDIDATE_DIR_STRING}/go.mod" ]]; then
            printf '%s\n' "${CANDIDATE_DIR_STRING}"
        fi
    done | sort -V
}

get_module_directory_list() {
    {
        printf '%s\n' "${REPOSITORY_ROOT_DIRECTORY_STRING}"

        if [[ -f "${REPOSITORY_ROOT_DIRECTORY_STRING}/.example/go.mod" ]]; then
            printf '%s\n' "${REPOSITORY_ROOT_DIRECTORY_STRING}/.example"
        fi

        local VERSIONED_DIR_STRING
        while IFS= read -r VERSIONED_DIR_STRING; do
            if [[ "" = "${VERSIONED_DIR_STRING}" ]]; then
                continue
            fi

            printf '%s\n' "${VERSIONED_DIR_STRING}"

            if [[ -f "${VERSIONED_DIR_STRING}/.example/go.mod" ]]; then
                printf '%s\n' "${VERSIONED_DIR_STRING}/.example"
            fi

            if [[ -d "${VERSIONED_DIR_STRING}/integrations" ]]; then
                find "${VERSIONED_DIR_STRING}/integrations" \
                    -maxdepth 4 \
                    -name go.mod \
                    -print \
                    2>/dev/null |
                    while IFS= read -r GO_MOD_PATH_STRING; do
                        if [[ "" = "${GO_MOD_PATH_STRING}" ]]; then
                            continue
                        fi
                        dirname "${GO_MOD_PATH_STRING}"
                    done
            fi
        done < <(get_versioned_module_directory_list)

        if [[ -d "${REPOSITORY_ROOT_DIRECTORY_STRING}/integrations" ]]; then
            find "${REPOSITORY_ROOT_DIRECTORY_STRING}/integrations" \
                -maxdepth 4 \
                -name go.mod \
                -print \
                2>/dev/null |
                while IFS= read -r GO_MOD_PATH_STRING; do
                    if [[ "" = "${GO_MOD_PATH_STRING}" ]]; then
                        continue
                    fi
                    dirname "${GO_MOD_PATH_STRING}"
                done
        fi
    } | sort -u
}

# the harness and tool modules sit outside go.work, so they are tidied with the workspace off, as all.sh vets and tests them
get_standalone_module_directory_list() {
    local STANDALONE_MODULE_STRING
    for STANDALONE_MODULE_STRING in .dev/e2e .dev/e2e/v4lib .dev/validate/typecheck; do
        if [[ -f "${REPOSITORY_ROOT_DIRECTORY_STRING}/${STANDALONE_MODULE_STRING}/go.mod" ]]; then
            printf '%s\n' "${REPOSITORY_ROOT_DIRECTORY_STRING}/${STANDALONE_MODULE_STRING}"
        fi
    done
}

append_module_commands() {
    local CONTAINER_DIRECTORY_STRING="${1:?}"
    local ENVIRONMENT_PREFIX_STRING="${2-}"

    if [[ "download" = "${MODE_STRING}" || "download-and-tidy" = "${MODE_STRING}" ]]; then
        BATCH_COMMAND_LIST+=("cd ${CONTAINER_DIRECTORY_STRING} && ${ENVIRONMENT_PREFIX_STRING}go mod download")
    fi

    if [[ "tidy" = "${MODE_STRING}" || "download-and-tidy" = "${MODE_STRING}" ]]; then
        BATCH_COMMAND_LIST+=("cd ${CONTAINER_DIRECTORY_STRING} && ${ENVIRONMENT_PREFIX_STRING}go mod tidy")
    fi
}

main() {
    BATCH_COMMAND_LIST=()

    local MODULE_DIRECTORY_STRING
    while IFS= read -r MODULE_DIRECTORY_STRING; do
        if [[ "" = "${MODULE_DIRECTORY_STRING}" ]]; then
            continue
        fi

        append_module_commands "$(container_path_for "${MODULE_DIRECTORY_STRING}")"
    done < <(get_module_directory_list)

    while IFS= read -r MODULE_DIRECTORY_STRING; do
        if [[ "" = "${MODULE_DIRECTORY_STRING}" ]]; then
            continue
        fi

        append_module_commands "$(container_path_for "${MODULE_DIRECTORY_STRING}")" "GOWORK=off "
    done < <(get_standalone_module_directory_list)

    run_section "go mod ${MODE_STRING}" "${TAG_VALIDATE}" "go" "mod" -- \
        run_batch_in_service_shell "${SERVICE_NAME_STRING}" "${BATCH_COMMAND_LIST[@]}"

    success "go mod ${MODE_STRING} completed"
}

main "$@"
