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

MODE_STRING="all"
SKIP_LIVE_BOOLEAN="false"
FRESH_BOOLEAN="false"

MODE_FLAG_STRING=""

for ARGUMENT_STRING in "$@"; do
    case "${ARGUMENT_STRING}" in
        -h)
            println "usage: all.sh [-h] [--all | --staged | --live | --e2e | --vulncheck | --compatibility | --apidiff | --defaults] [--skip-live] [--fresh]"
            println ""
            println "  -h               show this help and exit"
            println "  --all            validate all modules, the live integration suites and the live e2e run (default)"
            println "  --staged         validate only modules with staged changes (the vulnerability check runs only when a go.mod or go.sum is staged, the compatibility and api surface checks when any go source, go.mod or go.sum outside the example applications and the dev harness is)"
            println "  --live           run only the live integration suites (mirrors the ci live job)"
            println "  --e2e            run only the live e2e harness and stack checks (mirrors the ci e2e job)"
            println "  --vulncheck      run only the two vulnerability lanes: govulncheck against the vulncheck baseline, and every built version, tests included, against the vulnmodule baseline, which fails closed without the network"
            println "  --compatibility  run only the lane that builds every integration against the version its go.mod pins"
            println "  --apidiff        run only the lane that compares the exported surface of every published module with its last tag"
            println "  --defaults       run only the lane that checks v4/.documentation/DEFAULTS.md against the defaults of every v4-line module"
            println "  --skip-live      leave the live suites and the e2e run out of --all, for a hand run with no backends"
            println "  --fresh          run every unit of --all, ignoring the unit cache, and record them again"
            println ""
            println "--all skips a unit (a module of a lane, or a whole lane) whose inputs are unchanged since it last ran green,"
            println "recorded under .temp/validate-cache/; the documentary lanes always run, and the two vulnerability lanes are recorded per utc day"
            exit 0
            ;;
        --fresh)
            FRESH_BOOLEAN="true"
            ;;
        --skip-live)
            SKIP_LIVE_BOOLEAN="true"
            ;;
        --staged | --all | --live | --e2e | --vulncheck | --compatibility | --apidiff | --defaults)
            if [[ "" != "${MODE_FLAG_STRING}" && "${ARGUMENT_STRING}" != "${MODE_FLAG_STRING}" ]]; then
                fail "two modes given: ${MODE_FLAG_STRING} and ${ARGUMENT_STRING}; a run takes one"
            fi
            MODE_FLAG_STRING="${ARGUMENT_STRING}"
            MODE_STRING="${ARGUMENT_STRING#--}"
            ;;
        *)
            fail "unknown flag: ${ARGUMENT_STRING}"
            ;;
    esac
done

if [[ "true" = "${SKIP_LIVE_BOOLEAN}" && "all" != "${MODE_STRING}" ]]; then
    fail "--skip-live goes with --all only: the other modes run no live suite to leave out"
fi

if [[ "true" = "${FRESH_BOOLEAN}" && "all" != "${MODE_STRING}" ]]; then
    fail "--fresh goes with --all or --skip-live only: the other modes keep no unit cache"
fi

SERVICE_NAME_STRING="dev"

acquire_validation_lock

require_docker
require_docker_daemon

if ! docker_compose_service_exists "${SERVICE_NAME_STRING}"; then
    fail "missing docker compose service: ${SERVICE_NAME_STRING}"
fi

ensure_service_running "${SERVICE_NAME_STRING}"

GO_TAG_LIST_STRING_LIST=(
    ""
    "melody_env_embedded"
    "melody_static_embedded"
    "melody_env_embedded melody_static_embedded"
)

declare -A SOURCE_WALK_PACKAGE_LIST_MAP=(
    ["v4"]="./bound/ ./container/runtime/ ./wiring/"
)

CONTAINER_ROOT_PATH="/app"

run_section "generated files" "${TAG_VALIDATE}" "go" -- \
    run_in_service_shell "${SERVICE_NAME_STRING}" "bash ${CONTAINER_ROOT_PATH}/.dev/generate.sh"

container_path_for() {
    local HOST_DIRECTORY_STRING="${1:?}"

    local RELATIVE_PATH_STRING="${HOST_DIRECTORY_STRING#${REPOSITORY_ROOT_DIRECTORY_STRING}}"
    if [[ "" = "${RELATIVE_PATH_STRING}" || "/" = "${RELATIVE_PATH_STRING}" ]]; then
        printf '%s' "${CONTAINER_ROOT_PATH}"
        return 0
    fi

    printf '%s%s' "${CONTAINER_ROOT_PATH}" "${RELATIVE_PATH_STRING}"
}

run_go_checks() {
    local COMPONENT_DIRECTORY_STRING="${1:?}"
    local COMPONENT_TITLE_STRING="${2:?}"

    local CONTAINER_DIRECTORY_STRING
    CONTAINER_DIRECTORY_STRING="$(container_path_for "${COMPONENT_DIRECTORY_STRING}")"

    local BATCH_COMMAND_LIST=()

    local MODULE_DIRECTORY_STRING="${COMPONENT_DIRECTORY_STRING#${REPOSITORY_ROOT_DIRECTORY_STRING}/}"
    if [[ "${COMPONENT_DIRECTORY_STRING}" = "${REPOSITORY_ROOT_DIRECTORY_STRING}" ]]; then
        MODULE_DIRECTORY_STRING="."
    fi

    local SOURCE_WALK_PACKAGE_LIST_STRING="${SOURCE_WALK_PACKAGE_LIST_MAP[${MODULE_DIRECTORY_STRING}]-}"

    local TAGS_STRING
    for TAGS_STRING in "${GO_TAG_LIST_STRING_LIST[@]}"; do
        if [[ "" = "${TAGS_STRING}" ]]; then
            BATCH_COMMAND_LIST+=("cd ${CONTAINER_DIRECTORY_STRING} && go vet ./...")
            BATCH_COMMAND_LIST+=("cd ${CONTAINER_DIRECTORY_STRING} && go test ./...")
            if [[ "" != "${SOURCE_WALK_PACKAGE_LIST_STRING}" ]]; then
                BATCH_COMMAND_LIST+=("cd ${CONTAINER_DIRECTORY_STRING} && go test -count=1 ${SOURCE_WALK_PACKAGE_LIST_STRING}")
            fi
        else
            BATCH_COMMAND_LIST+=("cd ${CONTAINER_DIRECTORY_STRING} && go vet -tags '${TAGS_STRING}' ./...")
            BATCH_COMMAND_LIST+=("cd ${CONTAINER_DIRECTORY_STRING} && go test -tags '${TAGS_STRING}' ./...")
            if [[ "" != "${SOURCE_WALK_PACKAGE_LIST_STRING}" ]]; then
                BATCH_COMMAND_LIST+=("cd ${CONTAINER_DIRECTORY_STRING} && go test -count=1 -tags '${TAGS_STRING}' ${SOURCE_WALK_PACKAGE_LIST_STRING}")
            fi
        fi
    done

    run_cached_unit "go" "${MODULE_DIRECTORY_STRING}" "$(validation_cache_module_key "go" "${MODULE_DIRECTORY_STRING}" "${MODULE_DIRECTORY_STRING}")" \
        "${COMPONENT_TITLE_STRING}" "${TAG_VALIDATE}" "go" -- \
        run_batch_in_service_shell "${SERVICE_NAME_STRING}" "${BATCH_COMMAND_LIST[@]}"
}

LIVE_SERVICE_NAME_STRING_LIST=(
    "rabbitmq"
    "redis"
    "mysql"
    "postgres"
    "localstack"
)

LIVE_ENVIRONMENT_EXPORT_STRING="export AMQP_DSN='amqp://guest:guest@rabbitmq:5672/' REDIS_ADDRESS='redis:6379' MYSQL_DSN='melody:melody@tcp(mysql:3306)/melody_example' PGSQL_HOST='postgres' PGSQL_PORT='5432' PGSQL_DATABASE='melody_test' PGSQL_USER='melody' PGSQL_PASSWORD='melody' POSTGRES_DSN='postgres://melody:melody@postgres:5432/melody_test?sslmode=disable' MINIO_ENDPOINT='localstack:4566' MINIO_ACCESS_KEY='test' MINIO_SECRET_KEY='test'"

LIVE_V4_EXAMPLE_TEST_NAME_LIST_STRING="TestBuildSecondFactorBudgetLimiter_AFailedReleaseIsReturnedMarked TestRedis_TwoNamespacesOverOneClientWriteDisjointKeys TestHub_TheRedisBackplaneIsInstalledByTheHubsProvider TestRegisterServerSentEventHubService_ClosesTheHubBeforeTheRedisConnectionItsBackplaneCaptured TestOutboxSchema_ACreatedTableHoldsEveryColumnAndAnExistingOneIsNotAlteredOnMySql TestOutboxSchema_ACreatedTableHoldsALongBlobPayloadAndAnExistingOneIsLeftOnMySql TestAuditSchema_EnsureSchemaIndexesTheTrailByRowAndByTransactionOnMySql TestOutboxSchema_AConfiguredTableServesTheClaimTheResolutionsAndTheRequeueOnMySql TestRegisterCatalogSchemaService_TheNextResolutionAfterTheDatabaseAnswersPreparesTheCatalogue TestGeneratedServices_TheTrailsCloseWritesItsEntriesToTheDatabaseJournalOnMySql TestProductDeletionNotice_ACommittedDeleteLeavesExactlyOneNoticeAndARolledBackOneNoneOnMySql TestAccountWelcomeNotice_ACommittedCreationLeavesExactlyOneNoticeAndAFailedOrRolledBackOneNeitherOnMySql TestRedis_TheWelcomeEmailAndProductViewStoresCarryNoLayoutToken"
LIVE_V4_EXAMPLE_REPOSITORY_TEST_NAME_LIST_STRING="TestBunCategoryRepository_AReadInsideAUnitOfWorkSeesItsUncommittedWriteOnMySql TestBunRepositories_AWriteInsideAUnitOfWorkIsGoneAfterItsRollbackOnMySql TestBunRepositories_AMintInsideAUnitOfWorkReadsTheUnitsRowsAndLeavesAGapOnMySql TestBunRepositories_AMintOnAPoolOfOneOutsideAUnitAndOnAPoolOfTwoInsideOneCompletesOnMySql TestBunWelcomeEmailDeliveryRepository_SendsOncePerMessageIdAndTheRecordIsTheDatabasesOnMySql TestBunWelcomeEmailDeliveryRepository_AFailedSendLeavesTheIdFreeForTheRedeliveryOnMySql TestBunWelcomeEmailDeliveryRepository_TwoConsumersOfOneIdSendItOnceOnMySql"
LIVE_V4_EXAMPLE_PRODUCT_DOOR_TEST_NAME_LIST_STRING="TestProductPictureDoors_UploadReadReplaceAndDeleteAgainstTheObjectStoreOnLocalstack"


run_live_go_suites() {
    local UNIT_MODULE_LIST=()
    local UNIT_COMMAND_LIST=()

    local LIVE_MODULE_DIRECTORY_STRING
    while IFS= read -r LIVE_MODULE_DIRECTORY_STRING; do
        if [[ "" = "${LIVE_MODULE_DIRECTORY_STRING}" ]]; then
            continue
        fi

        local LIVE_MODULE_RELATIVE_PATH_STRING="${LIVE_MODULE_DIRECTORY_STRING#${REPOSITORY_ROOT_DIRECTORY_STRING}/}"

        UNIT_MODULE_LIST+=("${LIVE_MODULE_RELATIVE_PATH_STRING}")
        UNIT_COMMAND_LIST+=("${LIVE_ENVIRONMENT_EXPORT_STRING} && cd ${CONTAINER_ROOT_PATH}/${LIVE_MODULE_RELATIVE_PATH_STRING} && bash ${CONTAINER_ROOT_PATH}/.dev/validate/live-suite.sh")
    done < <(get_integration_module_directory_list)

    for LIVE_EXAMPLE_RELATIVE_PATH_STRING in .example v3/.example v4/.example; do
        UNIT_MODULE_LIST+=("${LIVE_EXAMPLE_RELATIVE_PATH_STRING}")
        UNIT_COMMAND_LIST+=("${LIVE_ENVIRONMENT_EXPORT_STRING} && cd ${CONTAINER_ROOT_PATH}/${LIVE_EXAMPLE_RELATIVE_PATH_STRING} && bash ${CONTAINER_ROOT_PATH}/.dev/validate/named-test.sh ./migration TestInitializeMigrationBookkeepingSurvivesConcurrentCreatorsOnPostgres")
    done

    UNIT_MODULE_LIST+=("v4/.example")
    UNIT_COMMAND_LIST+=("${LIVE_ENVIRONMENT_EXPORT_STRING} && cd ${CONTAINER_ROOT_PATH}/v4/.example && bash ${CONTAINER_ROOT_PATH}/.dev/validate/named-test.sh ./config ${LIVE_V4_EXAMPLE_TEST_NAME_LIST_STRING}")
    UNIT_MODULE_LIST+=("v4/.example")
    UNIT_COMMAND_LIST+=("${LIVE_ENVIRONMENT_EXPORT_STRING} && cd ${CONTAINER_ROOT_PATH}/v4/.example && bash ${CONTAINER_ROOT_PATH}/.dev/validate/named-test.sh ./repository ${LIVE_V4_EXAMPLE_REPOSITORY_TEST_NAME_LIST_STRING}")
    UNIT_MODULE_LIST+=("v4/.example")
    UNIT_COMMAND_LIST+=("${LIVE_ENVIRONMENT_EXPORT_STRING} && cd ${CONTAINER_ROOT_PATH}/v4/.example && bash ${CONTAINER_ROOT_PATH}/.dev/validate/named-test.sh ./handler/product ${LIVE_V4_EXAMPLE_PRODUCT_DOOR_TEST_NAME_LIST_STRING}")

    local UNIT_KEY_LIST=()
    local BACKEND_NEEDED_BOOLEAN="false"
    local UNIT_INDEX_INTEGER
    for UNIT_INDEX_INTEGER in "${!UNIT_MODULE_LIST[@]}"; do
        local UNIT_KEY_STRING=""
        if [[ "true" = "${VALIDATION_CACHE_ENABLED_BOOLEAN}" ]]; then
            UNIT_KEY_STRING="$(validation_cache_module_key "live" "${UNIT_COMMAND_LIST[${UNIT_INDEX_INTEGER}]}" "${UNIT_MODULE_LIST[${UNIT_INDEX_INTEGER}]}")"
            UNIT_KEY_STRING="$(validation_cache_key "${UNIT_KEY_STRING}" "backend ${VALIDATION_CACHE_BACKEND_IMAGE_DIGEST_STRING}" \
                "$(validation_cache_object_list .dev/validate/live-suite.sh .dev/validate/live-skip.baseline .dev/validate/named-test.sh)")"
        fi
        UNIT_KEY_LIST+=("${UNIT_KEY_STRING}")
        if ! validation_cache_has "${UNIT_KEY_STRING}"; then
            BACKEND_NEEDED_BOOLEAN="true"
        fi
    done

    section_start "melody live integration suites (mirrors the ci live job)" "${TAG_VALIDATE}" "go"

    if [[ "true" = "${BACKEND_NEEDED_BOOLEAN}" ]]; then
        docker_compose up -d --wait "${LIVE_SERVICE_NAME_STRING_LIST[@]}"
    fi

    for UNIT_INDEX_INTEGER in "${!UNIT_MODULE_LIST[@]}"; do
        run_cached_unit "live" "${UNIT_MODULE_LIST[${UNIT_INDEX_INTEGER}]}" "${UNIT_KEY_LIST[${UNIT_INDEX_INTEGER}]}" \
            "melody live suite: ${UNIT_MODULE_LIST[${UNIT_INDEX_INTEGER}]}" "${TAG_VALIDATE}" "go" -- \
            run_batch_in_service_shell "${SERVICE_NAME_STRING}" "${UNIT_COMMAND_LIST[${UNIT_INDEX_INTEGER}]}"
    done

    section_end "melody live integration suites (mirrors the ci live job)" "success" "${TAG_VALIDATE}" "go"
}

RACE_SUITE_SPECIFICATION_STRING_LIST=(
    ". ./bag/... ./cache/... ./clock/... ./container/... ./application/... ./config/... ./event/... ./exception/... ./httpclient/... ./logging/... ./cli/... ./validation/... ./session/... ./security/... ./http/... ./internal/..."
    "v2 ./bag/... ./cache/... ./clock/... ./container/... ./application/... ./config/... ./event/... ./exception/... ./httpclient/... ./logging/... ./cli/... ./validation/... ./session/... ./security/... ./http/... ./internal/..."
    "v3 ./bag/... ./cache/... ./clock/... ./container/... ./application/... ./config/... ./event/... ./exception/... ./httpclient/... ./logging/... ./cli/... ./mailer/... ./lock/... ./messagebus/... ./validation/... ./openapi/... ./session/... ./security/... ./http/... ./internal/..."
    "v4 ./bag/... ./cache/... ./clock/... ./container/... ./application/... ./config/... ./event/... ./exception/... ./httpclient/... ./logging/... ./cli/... ./mailer/... ./lock/... ./messagebus/... ./validation/... ./openapi/... ./session/... ./security/... ./http/... ./internal/... ./storage/..."
    "integrations/cron ./..."
    "integrations/cron/v2 ./..."
    "integrations/cron/v3 ./..."
    "integrations/cron/v4 ./..."
    "integrations/bunorm ./..."
    "integrations/bunorm/v2 ./..."
    "integrations/bunorm/v3 ./..."
    "integrations/bunorm/v4 ./..."
)

run_race_go_suites() {
    section_start "melody race detector on the concurrency-carrying core packages (mirrors the ci race job)" "${TAG_VALIDATE}" "go"

    local RACE_SUITE_SPECIFICATION_STRING
    for RACE_SUITE_SPECIFICATION_STRING in "${RACE_SUITE_SPECIFICATION_STRING_LIST[@]}"; do
        local RACE_MODULE_RELATIVE_PATH_STRING="${RACE_SUITE_SPECIFICATION_STRING%% *}"
        local RACE_PACKAGE_LIST_STRING="${RACE_SUITE_SPECIFICATION_STRING#* }"
        local RACE_COMMAND_STRING="cd ${CONTAINER_ROOT_PATH}/${RACE_MODULE_RELATIVE_PATH_STRING} && go test -race -count=1 ${RACE_PACKAGE_LIST_STRING}"

        run_cached_unit "race" "${RACE_MODULE_RELATIVE_PATH_STRING}" "$(validation_cache_module_key "race" "${RACE_COMMAND_STRING}" "${RACE_MODULE_RELATIVE_PATH_STRING}")" \
            "melody race detector: ${RACE_MODULE_RELATIVE_PATH_STRING}" "${TAG_VALIDATE}" "go" -- \
            run_batch_in_service_shell "${SERVICE_NAME_STRING}" "${RACE_COMMAND_STRING}"
    done

    section_end "melody race detector on the concurrency-carrying core packages (mirrors the ci race job)" "success" "${TAG_VALIDATE}" "go"
}

run_e2e_harness_checks() {
    local HARNESS_MODULE_STRING
    for HARNESS_MODULE_STRING in .dev/e2e .dev/e2e/v4lib; do
        if [[ ! -f "${REPOSITORY_ROOT_DIRECTORY_STRING}/${HARNESS_MODULE_STRING}/go.mod" ]]; then
            fail "the e2e harness module is missing: ${HARNESS_MODULE_STRING}/go.mod does not exist, so the harness lane cannot run. It is not optional — reporting success here would mean the whole lane silently contributed nothing"
        fi
    done

    local HARNESS_KEY_STRING=""
    if [[ "true" = "${VALIDATION_CACHE_ENABLED_BOOLEAN}" ]]; then
        HARNESS_KEY_STRING="$(validation_cache_key "lane e2e-harness" "unit .dev/e2e" \
            "$(validation_cache_object_list .github/workflows/ci.yml .dev/validate/all.sh .example/migration v3/.example/migration v4/.example/migration v4/.example/config v4/.example/repository v4/.example/handler/product v4/.documentation/guide)" \
            "$(validation_cache_object_list .dev/validate/{documentation,parity,citation,changelog}.{sh,baseline} .dev/validate/comment.baseline .dev/validate/comment-frozen.baseline .dev/validate/live-suite.sh)" \
            "$(validation_cache_closure_digest_list .dev/e2e .dev/e2e/v4lib .dev/validate/typecheck v4/.example)")"
    fi

    run_cached_unit "e2e-harness" ".dev/e2e" "${HARNESS_KEY_STRING}" \
        "melody e2e harness modules (.dev/e2e and .dev/e2e/v4lib, GOWORK=off)" "${TAG_VALIDATE}" "go" -- \
        run_batch_in_service_shell "${SERVICE_NAME_STRING}" \
        "cd ${CONTAINER_ROOT_PATH}/.dev/e2e && GOWORK=off go vet ./..." \
        "cd ${CONTAINER_ROOT_PATH}/.dev/e2e && GOWORK=off go test -count=1 ./..." \
        "cd ${CONTAINER_ROOT_PATH}/.dev/e2e/v4lib && GOWORK=off go vet ./..." \
        "cd ${CONTAINER_ROOT_PATH}/.dev/validate/typecheck && GOWORK=off go vet ./..." \
        "cd ${CONTAINER_ROOT_PATH}/.dev/validate/typecheck && GOWORK=off go test -count=1 ./..."

    run_section "melody vulnmodule band self-test (new hit, stale and malformed rows, --module, a missing SCANNED line, a failed comparator)" "${TAG_VALIDATE}" "vulnmodule" -- \
        "${REPOSITORY_ROOT_DIRECTORY_STRING}/.dev/validate/vulnmodule.sh" --self-test
}

run_documentation_checks() {
    if [[ ! -x "${REPOSITORY_ROOT_DIRECTORY_STRING}/.dev/validate/documentation.sh" ]]; then
        fail "the documentation check is missing or not executable: .dev/validate/documentation.sh. It is not optional — the ci job invokes it directly, so a skip here reports a pass locally against a lane that fails in ci; restore it or chmod +x it"
    fi

    run_section "melody package documentation against every major (mirrors the ci documentation job)" "${TAG_VALIDATE}" "docs" -- \
        "${REPOSITORY_ROOT_DIRECTORY_STRING}/.dev/validate/documentation.sh"
}

run_parity_checks() {
    if [[ ! -x "${REPOSITORY_ROOT_DIRECTORY_STRING}/.dev/validate/parity.sh" ]]; then
        fail "the parity check is missing or not executable: .dev/validate/parity.sh. It is not optional — the ci job invokes it directly, so a skip here reports a pass locally against a lane that fails in ci, and it is the only lane that compares one major against another at all; restore it or chmod +x it"
    fi

    run_section "melody v1 against v2 after the import path rewrite (mirrors the ci parity job)" "${TAG_VALIDATE}" "parity" -- \
        "${REPOSITORY_ROOT_DIRECTORY_STRING}/.dev/validate/parity.sh"
}

run_citation_checks() {
    if [[ ! -x "${REPOSITORY_ROOT_DIRECTORY_STRING}/.dev/validate/citation.sh" ]]; then
        fail "the citation check is missing or not executable: .dev/validate/citation.sh. It is not optional — the ci job invokes it directly, so a skip here reports a pass locally against a lane that fails in ci, and it is the only lane that asks whether what the documents claim exists at all; restore it or chmod +x it"
    fi

    run_section "melody document citations against the code of every major (mirrors the ci citation job)" "${TAG_VALIDATE}" "citation" -- \
        "${REPOSITORY_ROOT_DIRECTORY_STRING}/.dev/validate/citation.sh"
}

run_changelog_checks() {
    if [[ ! -x "${REPOSITORY_ROOT_DIRECTORY_STRING}/.dev/validate/changelog.sh" ]]; then
        fail "the changelog check is missing or not executable: .dev/validate/changelog.sh. It is not optional — the ci job invokes it directly, so a skip here reports a pass locally against a lane that fails in ci, and it is the only lane that reads a changelog heading at all; restore it or chmod +x it"
    fi

    run_section "melody changelog block shape across every major (mirrors the ci changelog job)" "${TAG_VALIDATE}" "changelog" -- \
        "${REPOSITORY_ROOT_DIRECTORY_STRING}/.dev/validate/changelog.sh"
}

run_vulncheck_checks() {
    if [[ ! -x "${REPOSITORY_ROOT_DIRECTORY_STRING}/.dev/validate/vulncheck.sh" ]]; then
        fail "the vulnerability check is missing or not executable: .dev/validate/vulncheck.sh. It is not optional — it is the only lane that reads a security advisory at all; restore it or chmod +x it"
    fi

    run_published_lane_per_module "vulncheck" "melody govulncheck over every module against the vulncheck baseline"

    if [[ ! -x "${REPOSITORY_ROOT_DIRECTORY_STRING}/.dev/validate/vulnmodule.sh" ]]; then
        fail "the module-level vulnerability check is missing or not executable: .dev/validate/vulnmodule.sh. It is not optional — it is the only lane that compares the version a module pins, for its consumers and its tests, with an advisory's range; restore it or chmod +x it"
    fi

    run_published_lane_per_module "vulnmodule" "melody built versions of every module, tests included, against the vulnmodule baseline (GOWORK=off)"
}

run_compatibility_checks() {
    if [[ ! -x "${REPOSITORY_ROOT_DIRECTORY_STRING}/.dev/validate/compatibility.sh" ]]; then
        fail "the compatibility check is missing or not executable: .dev/validate/compatibility.sh. It is not optional — it is the only lane that builds a published module against the version it declares, so a skip here reports a pass for the one class of defect every other lane is structurally blind to; restore it or chmod +x it"
    fi

    run_published_lane_per_module "compatibility" "melody integration modules against the version each go.mod pins (GOWORK=off)"
}

run_apidiff_checks() {
    if [[ ! -x "${REPOSITORY_ROOT_DIRECTORY_STRING}/.dev/validate/apidiff.sh" ]]; then
        fail "the api surface check is missing or not executable: .dev/validate/apidiff.sh. It is not optional — it is the only lane that compares what a module exports with what its last tag exported, so a skip here reports a pass for exactly the class of change a release has to decide on; restore it or chmod +x it"
    fi

    run_published_lane_per_module "apidiff" "melody exported surface of every published module against its last tag (apidiff)"
}

run_defaults_checks() {
    if [[ ! -x "${REPOSITORY_ROOT_DIRECTORY_STRING}/.dev/validate/defaults.sh" ]]; then
        fail "the defaults check is missing or not executable: .dev/validate/defaults.sh. It is not optional — it is the only lane that asks whether every default of the fourth major has its door or its reason; restore it or chmod +x it"
    fi

    local LINE_MODULE_LIST=("v4")
    local GO_MOD_PATH_STRING
    while IFS= read -r GO_MOD_PATH_STRING; do
        if [[ "" != "${GO_MOD_PATH_STRING}" ]]; then
            LINE_MODULE_LIST+=("$(dirname "${GO_MOD_PATH_STRING}")")
        fi
    done < <(cd "${REPOSITORY_ROOT_DIRECTORY_STRING}" && find integrations -path '*/.example' -prune -o -path '*/v4/go.mod' -print | sort)

    local UNIT_KEY_STRING=""
    if [[ "true" = "${VALIDATION_CACHE_ENABLED_BOOLEAN}" ]]; then
        UNIT_KEY_STRING="$(validation_cache_key "lane defaults" "unit v4 line" \
            "$(validation_cache_object_list v4/.documentation/DEFAULTS.md .dev/validate/defaults.baseline .dev/validate/defaults.not-doors .dev/validate/defaults.wide-fields .dev/validate/defaults.sh .dev/validate/typecheck)" \
            "$(validation_cache_closure_digest_list "${LINE_MODULE_LIST[@]}")")"
    fi

    run_cached_unit "defaults" "v4 line" "${UNIT_KEY_STRING}" \
        "melody defaults inventory of the fourth major against the code (DEFAULTS.md)" "${TAG_VALIDATE}" "defaults" -- \
        "${REPOSITORY_ROOT_DIRECTORY_STRING}/.dev/validate/defaults.sh"
}

validation_cache_baseline_row_list() {
    local BASELINE_PATH_STRING="${1:?}"

    if ! git -C "${REPOSITORY_ROOT_DIRECTORY_STRING}" cat-file -e "${VALIDATION_START_TREE_HASH_STRING}:${BASELINE_PATH_STRING}" 2>/dev/null; then
        return 0
    fi

    git -C "${REPOSITORY_ROOT_DIRECTORY_STRING}" show "${VALIDATION_START_TREE_HASH_STRING}:${BASELINE_PATH_STRING}" 2>/dev/null |
        awk -F '~' '"" == $0 || /^#/ { next } { module = $1; gsub(/^ +| +$/, "", module); print module "\t" $0 }'
}

run_published_lane_per_module() {
    local LANE_STRING="${1:?}"
    local TITLE_STRING="${2:?}"

    local SCRIPT_PATH_STRING="${REPOSITORY_ROOT_DIRECTORY_STRING}/.dev/validate/${LANE_STRING}.sh"

    if [[ "true" != "${VALIDATION_CACHE_ENABLED_BOOLEAN}" ]]; then
        run_cached_unit "${LANE_STRING}" "every module" "" "${TITLE_STRING}" "${TAG_VALIDATE}" "${LANE_STRING}" -- "${SCRIPT_PATH_STRING}"
        return
    fi

    local MODULE_LIST_STRING
    MODULE_LIST_STRING="$("${SCRIPT_PATH_STRING}" --list)"
    if [[ "" = "${MODULE_LIST_STRING}" ]]; then
        fail "the ${LANE_STRING} lane listed no module — keying it per module over nothing would report a pass over nothing"
    fi

    local ROW_LIST_STRING
    ROW_LIST_STRING="$(validation_cache_baseline_row_list ".dev/validate/${LANE_STRING}.baseline")"
    local COMPATIBILITY_ROW_LIST_STRING
    COMPATIBILITY_ROW_LIST_STRING="$(validation_cache_baseline_row_list .dev/validate/compatibility.baseline)"

    local ORPHAN_ROW_DIGEST_STRING
    ORPHAN_ROW_DIGEST_STRING="$(awk -F '\t' 'NR == FNR { known[$0] = 1; next } !($1 in known)' <(printf '%s\n' "${MODULE_LIST_STRING}") <(printf '%s\n' "${ROW_LIST_STRING}") | validation_cache_digest)"

    local LANE_KEY_STRING
    LANE_KEY_STRING="$(validation_cache_object_list ".dev/validate/${LANE_STRING}.sh")
orphan rows ${ORPHAN_ROW_DIGEST_STRING}
tags $(validation_cache_tag_digest)"
    if [[ "vulncheck" = "${LANE_STRING}" || "vulnmodule" = "${LANE_STRING}" ]]; then
        LANE_KEY_STRING="${LANE_KEY_STRING}
day $(date -u +%Y-%m-%d)"
    fi
    if [[ "vulnmodule" = "${LANE_STRING}" ]]; then
        LANE_KEY_STRING="${LANE_KEY_STRING}
$(validation_cache_object_list .dev/validate/typecheck)"
    fi
    if [[ "apidiff" = "${LANE_STRING}" ]]; then
        LANE_KEY_STRING="${LANE_KEY_STRING}
$(validation_cache_object_list v4/.documentation/CONTRACT.md .dev/validate/typecheck)"
    fi

    local MODULE_COUNT_INTEGER="0"
    local MISSED_MODULE_LIST=()
    local MISSED_KEY_LIST=()
    local MODULE_STRING
    while IFS= read -r MODULE_STRING; do
        if [[ "" = "${MODULE_STRING}" ]]; then
            continue
        fi
        MODULE_COUNT_INTEGER=$((MODULE_COUNT_INTEGER + 1))

        local MODULE_DIGEST_STRING
        if [[ "compatibility" = "${LANE_STRING}" ]]; then
            MODULE_DIGEST_STRING="$(awk -v module="${MODULE_STRING}" '$1 == module || $1 == ".dev/validate/typecheck"' "${VALIDATION_CACHE_WORK_DIRECTORY_PATH}/module-digest.list")"
        else
            MODULE_DIGEST_STRING="$(validation_cache_closure_digest_list "${MODULE_STRING}")"
        fi
        if ! awk -v module="${MODULE_STRING}" '$1 == module { found = 1 } END { exit !found }' <<<"${MODULE_DIGEST_STRING}"; then
            fail "the ${LANE_STRING} lane lists ${MODULE_STRING}, which owns no digest in the tree the run started on — its key would not read its files"
        fi

        local MODULE_ROW_LIST_STRING
        MODULE_ROW_LIST_STRING="$(awk -F '\t' -v module="${MODULE_STRING}" '$1 == module' <<<"${ROW_LIST_STRING}")"
        if [[ "vulncheck" = "${LANE_STRING}" ]]; then
            MODULE_ROW_LIST_STRING="${MODULE_ROW_LIST_STRING}
compatibility $(awk -F '\t' -v module="${MODULE_STRING}" '$1 == module' <<<"${COMPATIBILITY_ROW_LIST_STRING}")"
        fi

        local UNIT_KEY_STRING
        UNIT_KEY_STRING="$(validation_cache_key "lane ${LANE_STRING}" "unit ${MODULE_STRING}" "${LANE_KEY_STRING}" "${MODULE_DIGEST_STRING}" "rows ${MODULE_ROW_LIST_STRING}")"

        if validation_cache_has "${UNIT_KEY_STRING}"; then
            touch "${VALIDATION_CACHE_DIRECTORY_PATH}/${UNIT_KEY_STRING}"
            continue
        fi

        rm -f "${VALIDATION_CACHE_DIRECTORY_PATH}/${UNIT_KEY_STRING}"
        MISSED_MODULE_LIST+=("${MODULE_STRING}")
        MISSED_KEY_LIST+=("${UNIT_KEY_STRING}")
    done <<<"${MODULE_LIST_STRING}"

    local CACHED_COUNT_INTEGER=$((MODULE_COUNT_INTEGER - ${#MISSED_MODULE_LIST[@]}))
    if [[ 0 -lt ${CACHED_COUNT_INTEGER} ]]; then
        info "cached: ${TITLE_STRING}, ${CACHED_COUNT_INTEGER} of ${MODULE_COUNT_INTEGER} module(s) (unchanged since a green run)"
        VALIDATION_UNIT_SUMMARY_LIST+=("cached	0	${LANE_STRING}	${CACHED_COUNT_INTEGER} of ${MODULE_COUNT_INTEGER} module(s)")
    fi

    if [[ 0 -eq ${#MISSED_MODULE_LIST[@]} ]]; then
        return 0
    fi

    local ARGUMENT_LIST=()
    for MODULE_STRING in "${MISSED_MODULE_LIST[@]}"; do
        ARGUMENT_LIST+=("--module" "${MODULE_STRING}")
    done

    local UNIT_STRING="${#MISSED_MODULE_LIST[@]} of ${MODULE_COUNT_INTEGER} module(s)"
    local EXIT_CODE_INTEGER="0"
    run_section "${TITLE_STRING}, ${UNIT_STRING}" "${TAG_VALIDATE}" "${LANE_STRING}" -- "${SCRIPT_PATH_STRING}" "${ARGUMENT_LIST[@]}" || EXIT_CODE_INTEGER=$?

    if [[ 0 -ne ${EXIT_CODE_INTEGER} ]]; then
        VALIDATION_UNIT_SUMMARY_LIST+=("failed	${UTILITY_LAST_SECTION_DURATION_SECONDS_INTEGER}	${LANE_STRING}	${UNIT_STRING}")
        return ${EXIT_CODE_INTEGER}
    fi

    VALIDATION_UNIT_SUMMARY_LIST+=("ran	${UTILITY_LAST_SECTION_DURATION_SECONDS_INTEGER}	${LANE_STRING}	${UNIT_STRING}")

    if ! validation_cache_tree_unmoved; then
        return 0
    fi

    local INDEX_INTEGER
    for INDEX_INTEGER in "${!MISSED_MODULE_LIST[@]}"; do
        validation_cache_write "${MISSED_KEY_LIST[${INDEX_INTEGER}]}" "${LANE_STRING} ${MISSED_MODULE_LIST[${INDEX_INTEGER}]}"
    done
}

E2E_SERVICE_NAME_STRING_LIST=(
    "rabbitmq"
    "redis"
    "mysql"
    "postgres"
    "localstack"
    "mailpit"
    "prometheus"
    "otel-collector"
    "dev-v1"
    "dev-v2"
    "dev-v4"
    "load-balancer"
)

run_e2e_live_checks() {
    local STACK_MAJOR_STRING_LIST=("1" "2" "3" "4")

    local E2E_SCRIPT_PATH_STRING
    local STACK_MAJOR_STRING
    for E2E_SCRIPT_PATH_STRING in \
        "${REPOSITORY_ROOT_DIRECTORY_STRING}/.dev/e2e/run.sh" \
        $(for STACK_MAJOR_STRING in "${STACK_MAJOR_STRING_LIST[@]}"; do printf '%s\n' "${REPOSITORY_ROOT_DIRECTORY_STRING}/.dev/e2e/stack-v${STACK_MAJOR_STRING}.sh"; done); do
        if [[ ! -x "${E2E_SCRIPT_PATH_STRING}" ]]; then
            fail "the live e2e script is missing or not executable: ${E2E_SCRIPT_PATH_STRING#${REPOSITORY_ROOT_DIRECTORY_STRING}/}. It is not optional — this is the only lane that drives a booted application over the wire, so a skip here reports a pass for the class of defect nothing else can see; restore it or chmod +x it"
        fi
    done

    local RUN_KEY_STRING=""
    local -A STACK_KEY_STRING_MAP=()
    for STACK_MAJOR_STRING in "${STACK_MAJOR_STRING_LIST[@]}"; do
        STACK_KEY_STRING_MAP["${STACK_MAJOR_STRING}"]=""
    done
    if [[ "true" = "${VALIDATION_CACHE_ENABLED_BOOLEAN}" ]]; then
        local E2E_INPUT_STRING
        E2E_INPUT_STRING="$(validation_cache_e2e_input_list)"
        RUN_KEY_STRING="$(validation_cache_key "lane e2e" "unit run.sh" "${E2E_INPUT_STRING}")"
        for STACK_MAJOR_STRING in "${STACK_MAJOR_STRING_LIST[@]}"; do
            STACK_KEY_STRING_MAP["${STACK_MAJOR_STRING}"]="$(validation_cache_key "lane e2e" "unit stack-v${STACK_MAJOR_STRING}.sh" "${E2E_INPUT_STRING}")"
        done
    fi

    local ALL_CACHED_BOOLEAN="true"
    if ! validation_cache_has "${RUN_KEY_STRING}"; then
        ALL_CACHED_BOOLEAN="false"
    fi
    for STACK_MAJOR_STRING in "${STACK_MAJOR_STRING_LIST[@]}"; do
        if ! validation_cache_has "${STACK_KEY_STRING_MAP[${STACK_MAJOR_STRING}]}"; then
            ALL_CACHED_BOOLEAN="false"
        fi
    done
    if [[ "false" = "${ALL_CACHED_BOOLEAN}" ]]; then
        docker_compose up -d --wait "${E2E_SERVICE_NAME_STRING_LIST[@]}"
    fi

    run_cached_unit "e2e" "run.sh" "${RUN_KEY_STRING}" \
        "melody e2e harness live run (.dev/e2e/run.sh)" "${TAG_VALIDATE}" "e2e" -- \
        "${REPOSITORY_ROOT_DIRECTORY_STRING}/.dev/e2e/run.sh"

    for STACK_MAJOR_STRING in "${STACK_MAJOR_STRING_LIST[@]}"; do
        run_cached_unit "e2e" "stack-v${STACK_MAJOR_STRING}.sh" "${STACK_KEY_STRING_MAP[${STACK_MAJOR_STRING}]}" \
            "melody e2e stack checks of v${STACK_MAJOR_STRING} (.dev/e2e/stack-v${STACK_MAJOR_STRING}.sh)" "${TAG_VALIDATE}" "e2e" -- \
            "${REPOSITORY_ROOT_DIRECTORY_STRING}/.dev/e2e/stack-v${STACK_MAJOR_STRING}.sh"
    done
}

validation_cache_e2e_input_list() {
    local EXAMPLE_DIRECTORY_LIST=()

    local EXAMPLE_DIRECTORY_STRING
    while IFS= read -r EXAMPLE_DIRECTORY_STRING; do
        EXAMPLE_DIRECTORY_LIST+=("${EXAMPLE_DIRECTORY_STRING}")
    done < <(
        sed -nE 's#.*MELODY_DEV_EXAMPLE_DIR:[[:space:]]*(\$\{MELODY_DEV_EXAMPLE_DIR:-)?/app/([^}[:space:]]+).*#\2#p' "${REPOSITORY_ROOT_DIRECTORY_STRING}/.dev/docker/docker-compose.yml"
        local MAJOR_STRING
        for MAJOR_STRING in $(sed -nE 's/^MELODY_E2E_MAJORS="\$\{MELODY_E2E_MAJORS-([0-9 ]*)\}"$/\1/p' "${REPOSITORY_ROOT_DIRECTORY_STRING}/.dev/e2e/common.sh" | tr ' ' '\n'); do
            if [[ "1" = "${MAJOR_STRING}" ]]; then
                printf '.example\n'
            else
                printf 'v%s/.example\n' "${MAJOR_STRING}"
            fi
        done
    )

    if [[ 0 -eq ${#EXAMPLE_DIRECTORY_LIST[@]} ]]; then
        fail "the live e2e reads no example directory from the compose file or the harness defaults, so its unit key would name none of the applications it drives"
    fi

    validation_cache_closure_digest_list ".dev/e2e" ".dev/e2e/v4lib" "${EXAMPLE_DIRECTORY_LIST[@]}"
    validation_cache_object_list ".assets"
    printf 'backend %s\n' "${VALIDATION_CACHE_BACKEND_IMAGE_DIGEST_STRING}"

    local VARIABLE_NAME_STRING
    for VARIABLE_NAME_STRING in $(cat "${REPOSITORY_ROOT_DIRECTORY_STRING}"/.dev/e2e/*.sh | grep -oE '\$\{?[A-Z_][A-Z0-9_]*' | tr -d '${' | grep -vxE 'PATH|HOME|PWD|OLDPWD|SHLVL|RANDOM|LINENO|PIPESTATUS|BASH_SOURCE|BASHPID|IFS|TERM|USER' | sort -u); do
        local VARIABLE_VALUE_STRING
        if VARIABLE_VALUE_STRING="$(printenv "${VARIABLE_NAME_STRING}")"; then
            printf 'environment %s set %s\n' "${VARIABLE_NAME_STRING}" "${VARIABLE_VALUE_STRING}"
        else
            printf 'environment %s unset\n' "${VARIABLE_NAME_STRING}"
        fi
    done
}

VALIDATION_STAMP_FILE_PATH="${REPOSITORY_ROOT_DIRECTORY_STRING}/.temp/validate-stamp"
VALIDATION_START_TREE_HASH_STRING=""
VALIDATION_TREE_MOVED_BOOLEAN="false"

record_validation_start_tree_hash() {
    local IGNORED_GO_FILE_LIST_STRING
    IGNORED_GO_FILE_LIST_STRING="$(ignored_go_files_in_packages)"
    if [[ "" != "${IGNORED_GO_FILE_LIST_STRING}" ]]; then
        fail "ignored go files sit inside the module trees, which the lanes would compile and the stamp would not see — remove them first: $(printf '%s' "${IGNORED_GO_FILE_LIST_STRING}" | tr '\n' ' ')"
    fi

    if ! VALIDATION_START_TREE_HASH_STRING="$(compute_worktree_tree_hash)"; then
        VALIDATION_START_TREE_HASH_STRING=""
        warning "could not compute the worktree hash at the start of the run — no validation stamp will be written"
    fi
}

e2e_override_variable_list() {
    local VARIABLE_NAME_STRING
    for VARIABLE_NAME_STRING in $(sed -nE 's/^[[:space:]]*(export[[:space:]]+)?([A-Z_][A-Z0-9_]*)="\$\{([A-Z_][A-Z0-9_]*)-.*/\2 \3/p' "${REPOSITORY_ROOT_DIRECTORY_STRING}/.dev/e2e/common.sh" | awk '$1 == $2 { print $1 }'); do
        if printenv "${VARIABLE_NAME_STRING}" >/dev/null; then
            printf '%s\n' "${VARIABLE_NAME_STRING}"
        fi
    done
}

write_validation_stamp() {
    if [[ "" = "${VALIDATION_START_TREE_HASH_STRING}" ]]; then
        return 0
    fi

    local WORKTREE_TREE_HASH_STRING
    if ! WORKTREE_TREE_HASH_STRING="$(compute_worktree_tree_hash)"; then
        warning "could not compute the worktree hash — no validation stamp written, the pre-push hook will ask for a fresh full run"
        return 0
    fi

    local IGNORED_GO_FILE_LIST_STRING
    IGNORED_GO_FILE_LIST_STRING="$(ignored_go_files_in_packages)"
    if [[ "" != "${IGNORED_GO_FILE_LIST_STRING}" ]]; then
        warning "ignored go files appeared inside the module trees during the run — no validation stamp written: $(printf '%s' "${IGNORED_GO_FILE_LIST_STRING}" | tr '\n' ' ')"
        return 0
    fi

    if [[ "${VALIDATION_START_TREE_HASH_STRING}" != "${WORKTREE_TREE_HASH_STRING}" ]]; then
        warning "the worktree changed while the run validated it (${VALIDATION_START_TREE_HASH_STRING} at start, ${WORKTREE_TREE_HASH_STRING} now) — no validation stamp written, run the full gate again on the settled tree"
        return 0
    fi

    local E2E_OVERRIDE_LIST_STRING
    E2E_OVERRIDE_LIST_STRING="$(e2e_override_variable_list)"
    if [[ "" != "${E2E_OVERRIDE_LIST_STRING}" ]]; then
        warning "the live e2e ran with its defaults overridden ($(printf '%s' "${E2E_OVERRIDE_LIST_STRING}" | tr '\n' ' ')) — a narrowed or redirected e2e proves less than a push claims, so no validation stamp written"
        return 0
    fi

    if [[ "true" = "${VALIDATION_TREE_MOVED_BOOLEAN}" ]]; then
        warning "the worktree moved during the run and came back — a unit validated content the run did not start on, so no validation stamp written, run the full gate again on the settled tree"
        return 0
    fi

    mkdir -p "$(dirname "${VALIDATION_STAMP_FILE_PATH}")"
    printf '%s %s\n' "${WORKTREE_TREE_HASH_STRING}" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" > "${VALIDATION_STAMP_FILE_PATH}"
    info "validation stamp written for worktree tree ${WORKTREE_TREE_HASH_STRING}"
}

VALIDATION_CACHE_DIRECTORY_PATH="${REPOSITORY_ROOT_DIRECTORY_STRING}/.temp/validate-cache"
VALIDATION_CACHE_WORK_DIRECTORY_PATH="${REPOSITORY_ROOT_DIRECTORY_STRING}/.temp/validate-cache-work"
VALIDATION_CACHE_FORMAT_STRING="2"
VALIDATION_CACHE_RETENTION_DAYS_INTEGER="14"
VALIDATION_CACHE_ENABLED_BOOLEAN="false"
VALIDATION_CACHE_INFRASTRUCTURE_DIGEST_STRING=""
VALIDATION_CACHE_BACKEND_IMAGE_DIGEST_STRING=""
VALIDATION_UNIT_SUMMARY_LIST=()

VALIDATION_CACHE_INFRASTRUCTURE_PATH_LIST=(
    ".dev/docker"
    ".dev/generate.sh"
    ".dev/run-batch.sh"
    ".dev/test-exec.sh"
    ".dev/utility.sh"
    ".dev/validate/all.sh"
    ".dev/validate/named-test.sh"
    "go.work"
    "go.work.sum"
)

validation_cache_digest() {
    sha256sum | cut -d ' ' -f 1
}

validation_cache_object_list() {
    local OBJECT_PATH_STRING
    for OBJECT_PATH_STRING in "$@"; do
        printf '%s %s\n' "${OBJECT_PATH_STRING}" "$(git -C "${REPOSITORY_ROOT_DIRECTORY_STRING}" rev-parse --verify -q "${VALIDATION_START_TREE_HASH_STRING}:${OBJECT_PATH_STRING}" || printf 'absent')"
    done
}

validation_cache_embed_expression_list() {
    { git -C "${REPOSITORY_ROOT_DIRECTORY_STRING}" grep -I -E '^[[:space:]]*//go:embed[[:space:]]' "${VALIDATION_START_TREE_HASH_STRING}" -- '*.go' || true; } |
        awk -v tree="${VALIDATION_START_TREE_HASH_STRING}:" '
            {
                rest = substr($0, length(tree) + 1)
                separator = index(rest, ":")
                path = substr(rest, 1, separator - 1)
                directive = substr(rest, separator + 1)
                sub(/^[[:space:]]*\/\/go:embed[[:space:]]+/, "", directive)
                gsub(/"/, "", directive)
                directory = path
                if (sub(/\/[^\/]*$/, "", directory)) { prefix = directory "/" } else { prefix = "" }
                count = split(directive, pattern_list, /[[:space:]]+/)
                for (i = 1; i <= count; i++) {
                    pattern = pattern_list[i]
                    sub(/^all:/, "", pattern)
                    if ("" == pattern) { continue }
                    expression = prefix pattern
                    gsub(/[.+(){}|^$]/, "\\\\&", expression)
                    gsub(/\*/, "[^/]*", expression)
                    gsub(/\?/, "[^/]", expression)
                    print "^" expression "(/|$)"
                }
            }
        '
}

validation_cache_path_matches_embed() {
    awk 'NR == FNR { expression_list[++expression_count] = $0; next } { for (i = 1; i <= expression_count; i++) { if ($0 ~ expression_list[i]) { print; next } } }' "${VALIDATION_CACHE_WORK_DIRECTORY_PATH}/embed-expression.list" -
}

validation_cache_markdown_is_read_by_go() {
    if git -C "${REPOSITORY_ROOT_DIRECTORY_STRING}" grep -q -I -E '[A-Za-z0-9_-]\.md["`]' "${VALIDATION_START_TREE_HASH_STRING}" -- '*.go' ':!.dev/validate/typecheck/'; then
        return 0
    fi

    [[ "" != "$(validation_cache_path_matches_embed < "${VALIDATION_CACHE_WORK_DIRECTORY_PATH}/markdown.list")" ]]
}

validation_cache_tag_digest() {
    git -C "${REPOSITORY_ROOT_DIRECTORY_STRING}" tag -l --format='%(refname) %(objectname)' | validation_cache_digest
}

prepare_validation_cache() {
    if [[ "" = "${VALIDATION_START_TREE_HASH_STRING}" ]]; then
        warning "no worktree hash — the unit cache is off for this run, every unit runs"
        return 0
    fi

    mkdir -p "${VALIDATION_CACHE_DIRECTORY_PATH}"
    find "${VALIDATION_CACHE_DIRECTORY_PATH}" -type f -mtime "+${VALIDATION_CACHE_RETENTION_DAYS_INTEGER}" -delete 2>/dev/null || true

    rm -rf "${VALIDATION_CACHE_WORK_DIRECTORY_PATH}"
    mkdir -p "${VALIDATION_CACHE_WORK_DIRECTORY_PATH}"

    local WORK_PATH="${VALIDATION_CACHE_WORK_DIRECTORY_PATH}"

    git -C "${REPOSITORY_ROOT_DIRECTORY_STRING}" ls-tree -r "${VALIDATION_START_TREE_HASH_STRING}" > "${WORK_PATH}/tree.list"
    awk -F '\t' '$2 ~ /\.md$/ { print $2 }' "${WORK_PATH}/tree.list" > "${WORK_PATH}/markdown.list"
    validation_cache_embed_expression_list > "${WORK_PATH}/embed-expression.list"

    (cd "${REPOSITORY_ROOT_DIRECTORY_STRING}" && git ls-files -o -i --exclude-standard | grep -vE '^(\.dev-data|\.temp)/|/\.temp/' || true) |
        validation_cache_path_matches_embed > "${WORK_PATH}/ignored-embedded.list"
    if [[ -s "${WORK_PATH}/ignored-embedded.list" ]]; then
        (cd "${REPOSITORY_ROOT_DIRECTORY_STRING}" && git hash-object --stdin-paths < "${WORK_PATH}/ignored-embedded.list") |
            paste - "${WORK_PATH}/ignored-embedded.list" |
            awk -F '\t' '{ print "ignored blob " $1 "\t" $2 }' >> "${WORK_PATH}/tree.list"
    fi

    local EXCLUDE_MARKDOWN_STRING="1"
    if validation_cache_markdown_is_read_by_go; then
        EXCLUDE_MARKDOWN_STRING="0"
        warning "a go file reads a markdown file, so the documents stay in the module digests and a document edit re-runs its module"
    fi

    awk -F '\t' '$2 ~ /(^|\/)go\.mod$/ { directory = $2; if (!sub(/\/go\.mod$/, "", directory)) { directory = "." } print length(directory) "\t" directory }' "${WORK_PATH}/tree.list" |
        sort -rn |
        cut -f 2 > "${WORK_PATH}/module.list"

    awk -F '\t' -v exclude_markdown="${EXCLUDE_MARKDOWN_STRING}" '
        NR == FNR { module_list[++module_count] = $0; next }
        {
            path = $2
            split($1, meta, " ")
            if ("1" == exclude_markdown && "ignored" != meta[1] && path ~ /\.md$/) { next }
            owner = "."
            for (i = 1; i <= module_count; i++) {
                if ("." != module_list[i] && 1 == index(path, module_list[i] "/")) { owner = module_list[i]; break }
            }
            if ("." == owner && path ~ /^\.(dev|github)\//) { owner = "-" }
            print owner "\t" meta[1] " " meta[3] " " path
        }
    ' "${WORK_PATH}/module.list" "${WORK_PATH}/tree.list" > "${WORK_PATH}/owned.list"

    : > "${WORK_PATH}/module-digest.list"
    : > "${WORK_PATH}/module-path.list"
    : > "${WORK_PATH}/module-requirement.list"

    local MODULE_DIRECTORY_STRING
    while IFS= read -r MODULE_DIRECTORY_STRING; do
        printf '%s %s\n' "${MODULE_DIRECTORY_STRING}" "$(awk -F '\t' -v owner="${MODULE_DIRECTORY_STRING}" '$1 == owner { print $2 }' "${WORK_PATH}/owned.list" | validation_cache_digest)" >> "${WORK_PATH}/module-digest.list"

        local GO_MOD_PATH_STRING="${MODULE_DIRECTORY_STRING}/go.mod"
        if [[ "." = "${MODULE_DIRECTORY_STRING}" ]]; then
            GO_MOD_PATH_STRING="go.mod"
        fi

        git -C "${REPOSITORY_ROOT_DIRECTORY_STRING}" show "${VALIDATION_START_TREE_HASH_STRING}:${GO_MOD_PATH_STRING}" |
            awk -v directory="${MODULE_DIRECTORY_STRING}" -v path_file="${WORK_PATH}/module-path.list" -v requirement_file="${WORK_PATH}/module-requirement.list" '
                { gsub(/"/, "") }
                /^module[ \t]/ { print $2 " " directory >> path_file; next }
                /^require[ \t]*\(/ { block = 1; next }
                /^\)/ { block = 0; next }
                /^require[ \t]+github\.com\/precision-soft\/melody/ { print directory " " $2 >> requirement_file; next }
                1 == block && $1 ~ /^github\.com\/precision-soft\/melody/ { print directory " " $1 >> requirement_file }
            '
    done < "${WORK_PATH}/module.list"

    local DEV_CONTAINER_IMAGE_STRING
    DEV_CONTAINER_IMAGE_STRING="$(docker inspect --format '{{.Image}}' "$(docker_compose_no_log ps -q "${SERVICE_NAME_STRING}")" 2>/dev/null || printf 'absent %s %s' "$$" "$(date +%s%N)")"

    VALIDATION_CACHE_INFRASTRUCTURE_DIGEST_STRING="$({
        printf 'format %s\n' "${VALIDATION_CACHE_FORMAT_STRING}"
        printf 'markdown excluded %s\n' "${EXCLUDE_MARKDOWN_STRING}"
        printf 'image %s\n' "${DEV_CONTAINER_IMAGE_STRING}"
        validation_cache_object_list "${VALIDATION_CACHE_INFRASTRUCTURE_PATH_LIST[@]}"
        awk -F '\t' '$2 ~ /(^|\/)go\.(mod|sum)$/' "${WORK_PATH}/tree.list"
    } | validation_cache_digest)"

    ensure_docker_env_files >/dev/null
    local BACKEND_IMAGE_NAME_LIST_STRING
    if ! BACKEND_IMAGE_NAME_LIST_STRING="$(docker_compose_no_log --profile '*' config --images)" || [[ "" = "${BACKEND_IMAGE_NAME_LIST_STRING}" ]]; then
        fail "the compose file names no image, so the live and e2e unit keys could not name the backends they run against"
    fi

    VALIDATION_CACHE_BACKEND_IMAGE_DIGEST_STRING="$(sort -u <<<"${BACKEND_IMAGE_NAME_LIST_STRING}" |
        while IFS= read -r IMAGE_NAME_STRING; do
            printf '%s %s\n' "${IMAGE_NAME_STRING}" "$(docker image inspect --format '{{.Id}}' "${IMAGE_NAME_STRING}" 2>/dev/null || printf 'absent %s %s' "$$" "$(date +%s%N)")"
        done | validation_cache_digest)"

    VALIDATION_CACHE_ENABLED_BOOLEAN="true"
}

validation_cache_module_closure() {
    awk -v start_list="$*" '
        FILENAME == ARGV[1] { directory_of[$1] = directory_of[$1] " " $2; next }
        { requirement_of[$1] = requirement_of[$1] " " $2 }
        END {
            tail = split(start_list, queue, " ")
            for (i = 1; i <= tail; i++) { seen[queue[i]] = 1 }
            head = 1
            while (head <= tail) {
                directory = queue[head++]
                requirement_count = split(requirement_of[directory], requirement_list, " ")
                for (i = 1; i <= requirement_count; i++) {
                    found_count = split(directory_of[requirement_list[i]], found_list, " ")
                    for (j = 1; j <= found_count; j++) {
                        if (!(found_list[j] in seen)) { seen[found_list[j]] = 1; queue[++tail] = found_list[j] }
                    }
                }
            }
            for (directory in seen) { print directory }
        }
    ' "${VALIDATION_CACHE_WORK_DIRECTORY_PATH}/module-path.list" "${VALIDATION_CACHE_WORK_DIRECTORY_PATH}/module-requirement.list" | sort
}

validation_cache_closure_digest_list() {
    awk 'NR == FNR { wanted[$0] = 1; next } $1 in wanted' <(validation_cache_module_closure "$@") "${VALIDATION_CACHE_WORK_DIRECTORY_PATH}/module-digest.list"
}

validation_cache_source_walk_module_list() {
    local MODULE_DIRECTORY_STRING
    for MODULE_DIRECTORY_STRING in "$@"; do
        if [[ "" = "${SOURCE_WALK_PACKAGE_LIST_MAP[${MODULE_DIRECTORY_STRING}]-}" ]]; then
            continue
        fi

        awk -v major="${MODULE_DIRECTORY_STRING##*/}" -v module="${MODULE_DIRECTORY_STRING}" '$0 ~ ("^integrations/(.+/)?" major "(/.+)?$") || 1 == index($0, module "/")' "${VALIDATION_CACHE_WORK_DIRECTORY_PATH}/module.list"
    done
}

validation_cache_key() {
    if [[ "true" != "${VALIDATION_CACHE_ENABLED_BOOLEAN}" ]]; then
        return 0
    fi

    {
        printf 'infrastructure %s\n' "${VALIDATION_CACHE_INFRASTRUCTURE_DIGEST_STRING}"
        printf '%s\n' "$@"
    } | validation_cache_digest
}

validation_cache_module_key() {
    local LANE_STRING="${1:?}"
    local UNIT_STRING="${2:?}"
    shift 2

    if [[ "true" != "${VALIDATION_CACHE_ENABLED_BOOLEAN}" ]]; then
        return 0
    fi

    local SOURCE_WALK_MODULE_LIST=()
    mapfile -t SOURCE_WALK_MODULE_LIST < <(validation_cache_source_walk_module_list "$@")

    validation_cache_key "lane ${LANE_STRING}" "unit ${UNIT_STRING}" "$(validation_cache_closure_digest_list "$@" "${SOURCE_WALK_MODULE_LIST[@]}")"
}

validation_cache_has() {
    local KEY_STRING="${1-}"

    [[ "true" = "${VALIDATION_CACHE_ENABLED_BOOLEAN}" && "true" != "${FRESH_BOOLEAN}" && "" != "${KEY_STRING}" && -f "${VALIDATION_CACHE_DIRECTORY_PATH}/${KEY_STRING}" ]]
}

validation_cache_tree_unmoved() {
    if [[ "true" != "${VALIDATION_CACHE_ENABLED_BOOLEAN}" ]]; then
        return 1
    fi

    local WORKTREE_TREE_HASH_STRING=""
    WORKTREE_TREE_HASH_STRING="$(compute_worktree_tree_hash || true)"
    if [[ "${VALIDATION_START_TREE_HASH_STRING}" != "${WORKTREE_TREE_HASH_STRING}" || "" != "$(ignored_go_files_in_packages)" ]]; then
        VALIDATION_CACHE_ENABLED_BOOLEAN="false"
        VALIDATION_TREE_MOVED_BOOLEAN="true"
        warning "the worktree changed while the run validated it — the unit cache is off for the rest of the run and no validation stamp will be written"
        return 1
    fi
}

validation_cache_write() {
    local KEY_STRING="${1:?}"
    local UNIT_STRING="${2:?}"

    printf '%s %s\n' "${UNIT_STRING}" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" > "${VALIDATION_CACHE_DIRECTORY_PATH}/${KEY_STRING}.partial"
    mv -f "${VALIDATION_CACHE_DIRECTORY_PATH}/${KEY_STRING}.partial" "${VALIDATION_CACHE_DIRECTORY_PATH}/${KEY_STRING}"
}

validation_cache_record() {
    local KEY_STRING="${1-}"
    local UNIT_STRING="${2:?}"

    if [[ "" = "${KEY_STRING}" ]] || ! validation_cache_tree_unmoved; then
        return 0
    fi

    validation_cache_write "${KEY_STRING}" "${UNIT_STRING}"
}

run_cached_unit() {
    local LANE_STRING="${1:?}"
    local UNIT_STRING="${2:?}"
    local KEY_STRING="${3-}"
    shift 3

    if validation_cache_has "${KEY_STRING}"; then
        touch "${VALIDATION_CACHE_DIRECTORY_PATH}/${KEY_STRING}"
        info "cached: ${1:?} (unchanged since a green run)"
        VALIDATION_UNIT_SUMMARY_LIST+=("cached	0	${LANE_STRING}	${UNIT_STRING}")
        return 0
    fi

    if [[ "" != "${KEY_STRING}" ]]; then
        rm -f "${VALIDATION_CACHE_DIRECTORY_PATH}/${KEY_STRING}"
    fi

    local EXIT_CODE_INTEGER="0"
    run_section "$@" || EXIT_CODE_INTEGER=$?

    if [[ 0 -ne ${EXIT_CODE_INTEGER} ]]; then
        VALIDATION_UNIT_SUMMARY_LIST+=("failed	${UTILITY_LAST_SECTION_DURATION_SECONDS_INTEGER}	${LANE_STRING}	${UNIT_STRING}")
        return ${EXIT_CODE_INTEGER}
    fi

    VALIDATION_UNIT_SUMMARY_LIST+=("ran	${UTILITY_LAST_SECTION_DURATION_SECONDS_INTEGER}	${LANE_STRING}	${UNIT_STRING}")
    validation_cache_record "${KEY_STRING}" "${LANE_STRING} ${UNIT_STRING}"
}

print_validation_unit_summary() {
    if [[ 0 -eq ${#VALIDATION_UNIT_SUMMARY_LIST[@]} ]]; then
        return 0
    fi

    println ""
    println "unit summary (status, seconds, lane, unit):"
    printf '%s\n' "${VALIDATION_UNIT_SUMMARY_LIST[@]}" | awk -F '\t' '
        { printf "  %-7s %6s  %-14s %s\n", $1, $2 "s", $3, $4; count[$1]++; seconds[$1] += $2 }
        END { printf "  ran %d (%ds), cached %d, failed %d\n", count["ran"], seconds["ran"], count["cached"], count["failed"] }
    '
    println "  wall time ${SECONDS}s"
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

get_integration_module_directory_list() {
    {
        if [[ -d "${REPOSITORY_ROOT_DIRECTORY_STRING}/integrations" ]]; then
            find "${REPOSITORY_ROOT_DIRECTORY_STRING}/integrations" \
                -maxdepth 5 \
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

        local VERSIONED_DIR_STRING
        while IFS= read -r VERSIONED_DIR_STRING; do
            if [[ "" = "${VERSIONED_DIR_STRING}" ]]; then
                continue
            fi
            if [[ -d "${VERSIONED_DIR_STRING}/integrations" ]]; then
                find "${VERSIONED_DIR_STRING}/integrations" \
                    -maxdepth 5 \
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
    } | sort -u
}

has_staged_change_in_component() {
    local COMPONENT_DIRECTORY_STRING="${1:?}"

    local STAGED_PATH_LIST_STRING
    STAGED_PATH_LIST_STRING="$(git -C "${REPOSITORY_ROOT_DIRECTORY_STRING}" diff --cached --name-only 2>/dev/null || true)"
    if [[ "" = "${STAGED_PATH_LIST_STRING}" ]]; then
        return 1
    fi

    local COMPONENT_RELATIVE_PATH_STRING
    COMPONENT_RELATIVE_PATH_STRING="${COMPONENT_DIRECTORY_STRING#${REPOSITORY_ROOT_DIRECTORY_STRING}/}"
    if [[ "${COMPONENT_DIRECTORY_STRING}" = "${REPOSITORY_ROOT_DIRECTORY_STRING}" ]]; then
        COMPONENT_RELATIVE_PATH_STRING=""
    fi

    if [[ "" = "${COMPONENT_RELATIVE_PATH_STRING}" ]]; then
        local STAGED_PATH_STRING
        while IFS= read -r STAGED_PATH_STRING; do
            if [[ "${STAGED_PATH_STRING}" == .dev/* ]] || [[ "${STAGED_PATH_STRING}" == .github/* ]]; then
                continue
            fi
            local OWNER_DIRECTORY_STRING
            OWNER_DIRECTORY_STRING="$(dirname "${STAGED_PATH_STRING}")"
            while [[ "." != "${OWNER_DIRECTORY_STRING}" ]] && [[ ! -f "${REPOSITORY_ROOT_DIRECTORY_STRING}/${OWNER_DIRECTORY_STRING}/go.mod" ]]; do
                OWNER_DIRECTORY_STRING="$(dirname "${OWNER_DIRECTORY_STRING}")"
            done
            if [[ "." = "${OWNER_DIRECTORY_STRING}" ]]; then
                return 0
            fi
        done <<<"${STAGED_PATH_LIST_STRING}"
        return 1
    fi

    if grep -F -q "${COMPONENT_RELATIVE_PATH_STRING}/" <<<"${STAGED_PATH_LIST_STRING}"; then
        return 0
    fi

    return 1
}

run_versioned_modules() {
    local VERSIONED_DIR_STRING
    while IFS= read -r VERSIONED_DIR_STRING; do
        if [[ "" = "${VERSIONED_DIR_STRING}" ]]; then
            continue
        fi

        local VERSION_STRING
        VERSION_STRING="$(basename "${VERSIONED_DIR_STRING}")"

        run_go_checks "${VERSIONED_DIR_STRING}" "melody framework ${VERSION_STRING} (${VERSION_STRING} module)"

        if [[ -f "${VERSIONED_DIR_STRING}/.example/go.mod" ]]; then
            run_go_checks "${VERSIONED_DIR_STRING}/.example" "melody example app ${VERSION_STRING} (${VERSION_STRING}/.example)"
        fi
    done < <(get_versioned_module_directory_list)
}

run_versioned_modules_staged() {
    local VERSIONED_DIR_STRING
    while IFS= read -r VERSIONED_DIR_STRING; do
        if [[ "" = "${VERSIONED_DIR_STRING}" ]]; then
            continue
        fi

        local VERSION_STRING
        VERSION_STRING="$(basename "${VERSIONED_DIR_STRING}")"

        if has_staged_change_in_component "${VERSIONED_DIR_STRING}"; then
            run_go_checks "${VERSIONED_DIR_STRING}" "melody framework ${VERSION_STRING} (${VERSION_STRING} module)"
        else
            info "skip ${VERSION_STRING} module (no staged changes)"
        fi

        if [[ -f "${VERSIONED_DIR_STRING}/.example/go.mod" ]]; then
            if has_staged_change_in_component "${VERSIONED_DIR_STRING}/.example"; then
                run_go_checks "${VERSIONED_DIR_STRING}/.example" "melody example app ${VERSION_STRING} (${VERSION_STRING}/.example)"
            else
                info "skip ${VERSION_STRING}/.example (no staged changes)"
            fi
        fi
    done < <(get_versioned_module_directory_list)
}

main() {
    local ROOT_DIRECTORY_STRING
    ROOT_DIRECTORY_STRING="${REPOSITORY_ROOT_DIRECTORY_STRING}"

    if [[ "live" = "${MODE_STRING}" ]]; then
        run_live_go_suites

        success "validation completed"
        return 0
    fi

    if [[ "e2e" = "${MODE_STRING}" ]]; then
        run_e2e_live_checks

        success "validation completed"
        return 0
    fi

    if [[ "vulncheck" = "${MODE_STRING}" ]]; then
        run_vulncheck_checks

        success "validation completed"
        return 0
    fi

    if [[ "compatibility" = "${MODE_STRING}" ]]; then
        run_compatibility_checks

        success "validation completed"
        return 0
    fi

    if [[ "apidiff" = "${MODE_STRING}" ]]; then
        run_apidiff_checks

        success "validation completed"
        return 0
    fi

    if [[ "defaults" = "${MODE_STRING}" ]]; then
        run_defaults_checks

        success "validation completed"
        return 0
    fi

    if [[ "all" = "${MODE_STRING}" ]]; then
        trap print_validation_unit_summary EXIT

        record_validation_start_tree_hash
        prepare_validation_cache

        run_go_checks "${ROOT_DIRECTORY_STRING}" "melody framework (root module)"

        if [[ -f "${ROOT_DIRECTORY_STRING}/.example/go.mod" ]]; then
            run_go_checks "${ROOT_DIRECTORY_STRING}/.example" "melody example app (.example)"
        fi

        run_versioned_modules

        local INTEGRATION_MODULE_DIRECTORY_STRING
        while IFS= read -r INTEGRATION_MODULE_DIRECTORY_STRING; do
            if [[ "" = "${INTEGRATION_MODULE_DIRECTORY_STRING}" ]]; then
                continue
            fi
            run_go_checks "${INTEGRATION_MODULE_DIRECTORY_STRING}" "melody integration module: ${INTEGRATION_MODULE_DIRECTORY_STRING#${ROOT_DIRECTORY_STRING}/}"
        done < <(get_integration_module_directory_list)

        run_e2e_harness_checks

        run_documentation_checks

        run_parity_checks

        run_citation_checks

        run_changelog_checks

        run_vulncheck_checks

        run_compatibility_checks

        run_apidiff_checks

        run_defaults_checks

        run_race_go_suites

        if [[ "true" = "${SKIP_LIVE_BOOLEAN}" ]]; then
            info "skip live integration suites and live e2e run (--skip-live) — no validation stamp, the pre-push hook accepts only the full run"
        else
            run_live_go_suites
            run_e2e_live_checks
            write_validation_stamp
        fi

        success "validation completed"
        return 0
    fi

    section_start "staged validation" "${TAG_VALIDATE}" "staged"

    if has_staged_change_in_component "${ROOT_DIRECTORY_STRING}"; then
        run_go_checks "${ROOT_DIRECTORY_STRING}" "melody framework (root module)"
    else
        info "skip root module (no staged go/mod/sum changes)"
    fi

    if [[ -f "${ROOT_DIRECTORY_STRING}/.example/go.mod" ]]; then
        if has_staged_change_in_component "${ROOT_DIRECTORY_STRING}/.example"; then
            run_go_checks "${ROOT_DIRECTORY_STRING}/.example" "melody example app (.example)"
        else
            info "skip .example (no staged changes)"
        fi
    fi

    run_versioned_modules_staged

    local INTEGRATION_MODULE_DIRECTORY_STRING
    while IFS= read -r INTEGRATION_MODULE_DIRECTORY_STRING; do
        if [[ "" = "${INTEGRATION_MODULE_DIRECTORY_STRING}" ]]; then
            continue
        fi
        if has_staged_change_in_component "${INTEGRATION_MODULE_DIRECTORY_STRING}"; then
            run_go_checks "${INTEGRATION_MODULE_DIRECTORY_STRING}" "melody integration module: ${INTEGRATION_MODULE_DIRECTORY_STRING#${ROOT_DIRECTORY_STRING}/}"
        else
            info "skip integration module: ${INTEGRATION_MODULE_DIRECTORY_STRING#${ROOT_DIRECTORY_STRING}/}"
        fi
    done < <(get_integration_module_directory_list)

    local HARNESS_STAGED_PATH_LIST_STRING
    HARNESS_STAGED_PATH_LIST_STRING="$(git -C "${REPOSITORY_ROOT_DIRECTORY_STRING}" diff --cached --name-only 2>/dev/null || true)"
    if has_staged_change_in_component "${ROOT_DIRECTORY_STRING}/.dev/e2e" ||
        has_staged_change_in_component "${ROOT_DIRECTORY_STRING}/.dev/validate/typecheck" ||
        grep -qE '^(\.github/workflows/ci\.yml|\.dev/validate/all\.sh|\.dev/validate/((documentation|parity|citation|changelog)\.(sh|baseline)|comment(-frozen)?\.baseline|live-suite\.sh)|(v3/|v4/)?\.example/migration/.*|v4/\.example/(config|repository|handler/product)/.*)$' <<< "${HARNESS_STAGED_PATH_LIST_STRING}"; then
        run_e2e_harness_checks
    else
        info "skip .dev/e2e harness (no staged change to the harness, the type checker, ci.yml, all.sh, the documentary bands or the example paths its mirror test reads)"
    fi

    run_documentation_checks

    run_parity_checks

    run_citation_checks

    run_changelog_checks

    local STAGED_NAME_LIST_STRING
    STAGED_NAME_LIST_STRING="$(git -C "${REPOSITORY_ROOT_DIRECTORY_STRING}" diff --cached --name-only 2>/dev/null || true)"

    if grep -qE '(^|/)go\.(mod|sum)$|^\.dev/validate/(vulncheck|vulnmodule)\.(sh|baseline)$|^\.dev/validate/typecheck/vulnmodule/' <<<"${STAGED_NAME_LIST_STRING}"; then
        run_vulncheck_checks
    else
        info "skip vulnerability check (no staged go.mod or go.sum change)"
    fi

    local PUBLISHED_STAGED_NAME_LIST_STRING
    PUBLISHED_STAGED_NAME_LIST_STRING="$(grep -vE '(^|/)\.example/' <<<"${STAGED_NAME_LIST_STRING}" | grep -vE '^\.dev/' || true)"

    if grep -qE '\.go$|(^|/)go\.(mod|sum)$' <<<"${PUBLISHED_STAGED_NAME_LIST_STRING}" ||
        grep -qE '^(v4/\.documentation/CONTRACT\.md|\.dev/validate/(compatibility|apidiff)\.(sh|baseline)|\.dev/validate/typecheck/.*)$' <<<"${STAGED_NAME_LIST_STRING}"; then
        run_compatibility_checks
        run_apidiff_checks
    else
        info "skip compatibility and api surface checks (no staged go source, go.mod or go.sum outside the example applications and the dev harness, nor CONTRACT.md, either lane or the type checker)"
    fi

    if grep -qE '^(v4|integrations/.+/v4)/.*\.go$' <<<"${PUBLISHED_STAGED_NAME_LIST_STRING}" ||
        grep -qE '^(v4/\.documentation/DEFAULTS\.md|\.dev/validate/defaults\.(sh|baseline|not-doors|wide-fields)|\.dev/validate/typecheck/.*)$' <<<"${STAGED_NAME_LIST_STRING}"; then
        run_defaults_checks
    else
        info "skip defaults inventory check (no staged v4-line go source, DEFAULTS.md, defaults lane or type checker change)"
    fi

    section_end "staged validation" "success" "${TAG_VALIDATE}" "staged"
    success "validation completed"
}

main "$@"
