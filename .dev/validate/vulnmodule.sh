#!/usr/bin/env bash

# Compares the version of every module a Go module of the tree is built from, its tests included, with the
# affected ranges of the vulnerability database, and gates on every version inside one.
#
#   .dev/validate/vulnmodule.sh [--report]
#   .dev/validate/vulnmodule.sh --module DIR [--module DIR ...]
#   .dev/validate/vulnmodule.sh --list
#   .dev/validate/vulnmodule.sh --self-test
#   .dev/validate/vulnmodule.sh --help
#
# vulncheck.sh asks whether this code reaches a vulnerable symbol, and two answers it gives are blind by
# construction: a module of an unreleased major scans through go.work, which lifts a dependency to the highest
# version any workspace module requires, so a module whose own go.mod pins a vulnerable version is clean there and
# vulnerable for every consumer; and govulncheck does not follow a symbol a package reaches only from its test
# files. This band asks the version question instead, the way a consumer resolves the module: for every module,
# with the workspace off, the versions its own go.mod pins, and every local module no tag releases replaced by its
# directory through an alternate go.mod under .temp/vulnmodule/ (the tree is never written), it lists the modules
# `go list -deps -test` builds packages from and compares each version with the affected ranges of the database.
# A replace naming another module version is compared under the replacement's path and version. The build is
# listed for linux/amd64, darwin/arm64 and windows/amd64, each with cgo on, and the hits are judged on the union:
# a hit only some platforms build names them. The six pairs of the three systems on amd64 and arm64 took 4.7
# times one platform's run (42 s against 9 s), so each system is read once, on its most common architecture. go list writes only the alternate go.mod, and a requirement of it
# go list moved is a named error, since the versions listed would then not be the ones the module pins.
#
# The database is vuln.go.dev, the one govulncheck reads: its module index names the candidates and each
# candidate advisory's own ranges decide; a version in it that is not a semantic version is an error. Every read
# is retried once after a short pause and then fails the band: with no network, or the database down, the band
# fails closed and never passes.
#
# Not compared: the main module, a module a local directory replaces and the standard library. The first two
# are this repository's own code; the toolchain is vulncheck.sh's, and vulncheck.sh does not follow a test
# file, so a standard library symbol reached only from a test is seen by neither band.
#
# The modules compared are vulncheck.sh's set plus .dev/validate/typecheck, the module this band's own
# comparator builds from, so every go.mod of the tree is compared and none is excluded.
#
# A version inside a range lands in `vulnmodule.baseline`, one line per module, advisory and version, with a
# mandatory reason. The baseline is bidirectional like vulncheck's: a hit with no line fails the check, and a
# line whose hit no longer occurs fails it just as loudly, so a raised version or a withdrawn advisory demands
# the line be deleted.
#
# The band needs the development container for the toolchain, which builds the comparator under
# .dev/validate/typecheck/vulnmodule, and the network for the module download and the database.
#
# `--report` prints the current hits as baseline-shaped rows, the version that fixes each in the reason's place.
#
# `--module DIR` compares only the named modules and only their baseline rows; a row naming no discovered module
# is still stale. `--list` prints the discovered modules and needs no container: all.sh reads it to key the band
# per module.
#
# `--self-test` runs the band's own comparison of hits and baseline rows over fixture modules, a fixture
# comparator output and a fixture baseline under .temp/vulnmodule-self-test/, and needs neither the container nor
# the network: a new hit, a stale row, a malformed row, a missing SCANNED line, an ERROR line and a comparator
# that did not run each fail, --module filters the rows, and a matching baseline passes. It drives the band
# through three test-only flags, --fixture-discovered FILE, --fixture-scan FILE and --fixture-baseline FILE, which
# stand in for the discovery, the container's comparator output and the baseline.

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

REPORT_BOOLEAN="false"
LIST_BOOLEAN="false"
SELF_TEST_BOOLEAN="false"
FIXTURE_DISCOVERED_FILE_PATH=""
FIXTURE_SCAN_FILE_PATH=""
FIXTURE_BASELINE_FILE_PATH=""
REQUESTED_MODULE_LIST_STRING=""
while [[ 0 -lt $# ]]; do
    case "${1}" in
        --report) REPORT_BOOLEAN="true" ;;
        --list) LIST_BOOLEAN="true" ;;
        --self-test) SELF_TEST_BOOLEAN="true" ;;
        --help)
            # the header above, every comment line from the third on, is the band's help
            awk 'NR > 2 && /^#/ { sub(/^# ?/, ""); print; next } NR > 2 { exit }' "${BASH_SOURCE[0]}"
            exit 0
            ;;
        --fixture-discovered|--fixture-scan|--fixture-baseline)
            if [[ ! -f "${2-}" ]]; then
                fail "${1} takes an existing file"
            fi
            case "${1}" in
                --fixture-discovered) FIXTURE_DISCOVERED_FILE_PATH="${2}" ;;
                --fixture-scan) FIXTURE_SCAN_FILE_PATH="${2}" ;;
                --fixture-baseline) FIXTURE_BASELINE_FILE_PATH="${2}" ;;
            esac
            shift
            ;;
        --module)
            if [[ "" = "${2-}" ]]; then
                fail "--module takes a module directory relative to the repository root"
            fi
            REQUESTED_MODULE_LIST_STRING="${REQUESTED_MODULE_LIST_STRING}${2}"$'\n'
            shift
            ;;
        *) fail "unknown flag: ${1}" ;;
    esac
    shift
done

if [[ "" != "${REQUESTED_MODULE_LIST_STRING}" && ( "true" = "${REPORT_BOOLEAN}" || "true" = "${LIST_BOOLEAN}" ) ]]; then
    fail "--module goes with neither --report nor --list: both answer for every module"
fi

SERVICE_NAME_STRING="dev"
CONTAINER_ROOT_PATH="/app"
BASELINE_FILE_PATH="${REPOSITORY_ROOT_DIRECTORY_STRING}/.dev/validate/vulnmodule.baseline"
SCRATCH_RELATIVE_PATH=".temp/vulnmodule"
TYPECHECK_MODULE_RELATIVE_PATH=".dev/validate/typecheck"

if [[ "true" = "${SELF_TEST_BOOLEAN}" ]]; then
    run_self_test() {
        local SELF_TEST_DIRECTORY_PATH="${REPOSITORY_ROOT_DIRECTORY_STRING}/.temp/vulnmodule-self-test"
        local SCRIPT_PATH_STRING="${REPOSITORY_ROOT_DIRECTORY_STRING}/.dev/validate/vulnmodule.sh"
        rm -rf "${SELF_TEST_DIRECTORY_PATH}"
        mkdir -p "${SELF_TEST_DIRECTORY_PATH}"

        printf 'fixture/alpha\nfixture/beta\n' >"${SELF_TEST_DIRECTORY_PATH}/discovered.list"
        printf 'fixture/alpha\tHIT\texample.com/vulnerable\tv1.0.0\tGO-0000-0001\tv1.1.0\t\nfixture/alpha\tSCANNED\t3\nfixture/beta\tHIT\texample.com/vulnerable\tv1.0.0\tGO-0000-0001\tv1.1.0\twindows/amd64\nfixture/beta\tSCANNED\t2\n' >"${SELF_TEST_DIRECTORY_PATH}/scan.out"
        printf 'fixture/alpha\tHIT\texample.com/vulnerable\tv1.0.0\tGO-0000-0001\tv1.1.0\t\nfixture/alpha\tSCANNED\t3\n' >"${SELF_TEST_DIRECTORY_PATH}/scan-alpha.out"
        printf 'fixture/alpha\tHIT\texample.com/vulnerable\tv1.0.0\tGO-0000-0001\tv1.1.0\t\nfixture/alpha\tSCANNED\t3\n' >"${SELF_TEST_DIRECTORY_PATH}/scan-missing-scanned.out"
        printf 'fixture/alpha\tSCANNED\t3\nfixture/beta\tERROR\tgo list -deps -test on linux/amd64: exit status 1\n' >"${SELF_TEST_DIRECTORY_PATH}/scan-error.out"
        printf 'PROTOCOL\tTOOL-FAILED\t2\nPROTOCOL\tDETAIL\tread the vulnerability database index: dial tcp: lookup vuln.go.dev: no such host\n' >"${SELF_TEST_DIRECTORY_PATH}/scan-tool-failed.out"

        local ALPHA_ROW_STRING='fixture/alpha ~ GO-0000-0001 ~ example.com/vulnerable@v1.0.0 ~ a fixture reason'
        local BETA_ROW_STRING='fixture/beta ~ GO-0000-0001 ~ example.com/vulnerable@v1.0.0 ~ a fixture reason'
        printf '%s\n%s\n' "${ALPHA_ROW_STRING}" "${BETA_ROW_STRING}" >"${SELF_TEST_DIRECTORY_PATH}/baseline-matching"
        printf '%s\n' "${ALPHA_ROW_STRING}" >"${SELF_TEST_DIRECTORY_PATH}/baseline-new-hit"
        printf '%s\n%s\nfixture/alpha ~ GO-0000-0002 ~ example.com/other@v2.0.0 ~ a fixture reason\n' "${ALPHA_ROW_STRING}" "${BETA_ROW_STRING}" >"${SELF_TEST_DIRECTORY_PATH}/baseline-stale"
        # the beta row with its reason left empty: with the reason check gone it would match the hit and pass
        printf '%s\nfixture/beta ~ GO-0000-0001 ~ example.com/vulnerable@v1.0.0 ~ \n' "${ALPHA_ROW_STRING}" >"${SELF_TEST_DIRECTORY_PATH}/baseline-malformed"
        printf '%s\n%s\nfixture/gone ~ GO-0000-0001 ~ example.com/vulnerable@v1.0.0 ~ a fixture reason\n' "${ALPHA_ROW_STRING}" "${BETA_ROW_STRING}" >"${SELF_TEST_DIRECTORY_PATH}/baseline-undiscovered"

        local CASE_COUNT_INTEGER="0"
        local FAILED_CASE_LIST_STRING=""
        # case name, expected exit (0 or 1), a fixed string the output must hold, scan file, baseline file, extra flags
        run_self_test_case() {
            local CASE_NAME_STRING="${1}"
            local EXPECTED_EXIT_STRING="${2}"
            local EXPECTED_TEXT_STRING="${3}"
            local SCAN_FILE_NAME_STRING="${4}"
            local BASELINE_FILE_NAME_STRING="${5}"
            shift 5
            CASE_COUNT_INTEGER=$((CASE_COUNT_INTEGER + 1))

            local CASE_OUTPUT_STRING
            local CASE_EXIT_INTEGER="0"
            CASE_OUTPUT_STRING="$("${SCRIPT_PATH_STRING}" --fixture-discovered "${SELF_TEST_DIRECTORY_PATH}/discovered.list" --fixture-scan "${SELF_TEST_DIRECTORY_PATH}/${SCAN_FILE_NAME_STRING}" --fixture-baseline "${SELF_TEST_DIRECTORY_PATH}/${BASELINE_FILE_NAME_STRING}" "$@" 2>&1)" || CASE_EXIT_INTEGER="$?"

            if [[ "${EXPECTED_EXIT_STRING}" != "${CASE_EXIT_INTEGER}" ]] || ! grep -Fq -- "${EXPECTED_TEXT_STRING}" <<<"${CASE_OUTPUT_STRING}"; then
                FAILED_CASE_LIST_STRING="${FAILED_CASE_LIST_STRING}${CASE_NAME_STRING}: exit ${CASE_EXIT_INTEGER}, want ${EXPECTED_EXIT_STRING} and \"${EXPECTED_TEXT_STRING}\""$'\n'"$(printf '%s\n' "${CASE_OUTPUT_STRING}" | tail -3)"$'\n'
            fi
        }

        run_self_test_case "a matching baseline passes" 0 "every built version inside an affected range is filed" scan.out baseline-matching
        run_self_test_case "a new hit fails, naming the platforms that alone build it" 1 "new built version inside an affected range: example.com/vulnerable@v1.0.0 in fixture/beta, GO-0000-0001 (https://pkg.go.dev/vuln/GO-0000-0001), fixed in v1.1.0, only on windows/amd64" scan.out baseline-new-hit
        run_self_test_case "a stale row fails" 1 "stale baseline row: GO-0000-0002 on example.com/other@v2.0.0 in fixture/alpha" scan.out baseline-stale
        run_self_test_case "a malformed row fails" 1 "malformed baseline line" scan.out baseline-malformed
        run_self_test_case "--module leaves another module's rows out" 0 "1 of 2 discovered module(s) compared" scan-alpha.out baseline-matching --module fixture/alpha
        run_self_test_case "--module still fails a row naming no discovered module" 1 "stale baseline row: GO-0000-0001 on example.com/vulnerable@v1.0.0 in fixture/gone" scan-alpha.out baseline-undiscovered --module fixture/alpha
        run_self_test_case "--module refuses a module not discovered" 1 "fixture/gone" scan-alpha.out baseline-matching --module fixture/gone
        run_self_test_case "a missing SCANNED line fails" 1 "compared 1 of 2 modules" scan-missing-scanned.out baseline-matching
        run_self_test_case "an ERROR line fails" 1 "the build list could not be read for: fixture/beta" scan-error.out baseline-matching
        run_self_test_case "a comparator that did not run fails closed" 1 "no such host" scan-tool-failed.out baseline-matching

        if [[ "" != "${FAILED_CASE_LIST_STRING}" ]]; then
            printf '%s' "${FAILED_CASE_LIST_STRING}"
            fail "the band's self-test failed — the comparison of hits and baseline rows no longer answers as pinned"
        fi
        success "the band's self-test passed: ${CASE_COUNT_INTEGER} case(s)"
    }
    run_self_test
    exit 0
fi

# one module set for both vulnerability bands, vulncheck.sh's: the root module, the versioned majors, every example
# application, every integration module and the e2e harness; this band adds the type checker's module, which its
# own comparator builds from and which vulncheck.sh, scanning the published code, leaves out
if [[ "" != "${FIXTURE_DISCOVERED_FILE_PATH}" ]]; then
    DISCOVERED_MODULE_LIST_STRING="$(cat "${FIXTURE_DISCOVERED_FILE_PATH}")"
else
    DISCOVERED_MODULE_LIST_STRING="$("${REPOSITORY_ROOT_DIRECTORY_STRING}/.dev/validate/vulncheck.sh" --list)"
    if [[ "" != "${DISCOVERED_MODULE_LIST_STRING}" ]] && ! grep -Fxq -- "${TYPECHECK_MODULE_RELATIVE_PATH}" <<<"${DISCOVERED_MODULE_LIST_STRING}"; then
        DISCOVERED_MODULE_LIST_STRING="${DISCOVERED_MODULE_LIST_STRING}"$'\n'"${TYPECHECK_MODULE_RELATIVE_PATH}"
    fi
fi
if [[ "" != "${FIXTURE_BASELINE_FILE_PATH}" ]]; then
    BASELINE_FILE_PATH="${FIXTURE_BASELINE_FILE_PATH}"
fi

if [[ "" = "${DISCOVERED_MODULE_LIST_STRING}" ]]; then
    fail "no Go module found to compare — an empty module list here would report a pass over nothing"
fi

if [[ "true" = "${LIST_BOOLEAN}" ]]; then
    printf '%s\n' "${DISCOVERED_MODULE_LIST_STRING}"
    exit 0
fi

SELECTED_MODULE_LIST_STRING="${DISCOVERED_MODULE_LIST_STRING}"
if [[ "" != "${REQUESTED_MODULE_LIST_STRING}" ]]; then
    SELECTED_MODULE_LIST_STRING="$(select_requested_module_list "${REQUESTED_MODULE_LIST_STRING}" <<<"${DISCOVERED_MODULE_LIST_STRING}")"
fi

MODULE_RELATIVE_PATH_LIST=()
while IFS= read -r MODULE_RELATIVE_PATH_STRING; do
    if [[ "" = "${MODULE_RELATIVE_PATH_STRING}" ]]; then
        continue
    fi
    MODULE_RELATIVE_PATH_LIST+=("${MODULE_RELATIVE_PATH_STRING}")
done <<<"${SELECTED_MODULE_LIST_STRING}"

if [[ "" != "${FIXTURE_SCAN_FILE_PATH}" ]]; then
    SCAN_OUTPUT_STRING="$(cat "${FIXTURE_SCAN_FILE_PATH}")"
else
    acquire_validation_lock

    require_docker
    require_docker_daemon

    if ! docker_compose_service_exists "${SERVICE_NAME_STRING}"; then
        fail "missing docker compose service: ${SERVICE_NAME_STRING}"
    fi

    ensure_service_running "${SERVICE_NAME_STRING}"

    # the module paths a tag has released resolve from the proxy at the version a go.mod pins, as a consumer gets them;
    # every other local module, a major under construction, is replaced by its directory
    RELEASED_MODULE_PATH_LIST_STRING="$(released_melody_module_path_list "${REPOSITORY_ROOT_DIRECTORY_STRING}")"
    if [[ "" = "${RELEASED_MODULE_PATH_LIST_STRING}" ]]; then
        fail "no released melody major was read from the tags — without them every local module would replace its published version"
    fi
    mkdir -p "${REPOSITORY_ROOT_DIRECTORY_STRING}/${SCRATCH_RELATIVE_PATH}"
    printf '%s\n' "${RELEASED_MODULE_PATH_LIST_STRING}" >"${REPOSITORY_ROOT_DIRECTORY_STRING}/${SCRATCH_RELATIVE_PATH}/released.list"

    # one container invocation for the whole comparison: the comparator prints one line per module and hit, each
    # naming the module it is about, so a module that produced no SCANNED line is detected on the host rather than
    # counted as clean; a build failure of the comparator hands its last lines to the host
    SCAN_OUTPUT_STRING="$(
        docker_compose_no_log exec -T "${SERVICE_NAME_STRING}" sh -s -- "${CONTAINER_ROOT_PATH}" "${SCRATCH_RELATIVE_PATH}" "${MODULE_RELATIVE_PATH_LIST[@]}" <<'CONTAINER_SCRIPT'
    set -u
    ROOT_PATH="$1"
    SCRATCH_PATH="$2"
    shift 2
    TOOL_BINARY="/tmp/melody-vulnmodule"
    BUILD_OUTPUT="$(cd "${ROOT_PATH}/.dev/validate/typecheck" && GOWORK=off go build -o "${TOOL_BINARY}" ./vulnmodule 2>&1)"
    if [ 0 -ne $? ]; then
        printf 'PROTOCOL\tBUILD-FAILED\n'
        printf '%s\n' "${BUILD_OUTPUT}" | tail -5 | awk '{ print "PROTOCOL\tDETAIL\t" $0 }' | tr -d '\r'
        exit 0
    fi
    cd "${ROOT_PATH}"
    TOOL_OUTPUT="$("${TOOL_BINARY}" -root "${ROOT_PATH}" -released "${ROOT_PATH}/${SCRATCH_PATH}/released.list" -scratch "${ROOT_PATH}/${SCRATCH_PATH}" "$@" 2>&1)"
    TOOL_EXIT_CODE=$?
    if [ 0 -ne "${TOOL_EXIT_CODE}" ]; then
        printf 'PROTOCOL\tTOOL-FAILED\t%s\n' "${TOOL_EXIT_CODE}"
        printf '%s\n' "${TOOL_OUTPUT}" | tail -5 | awk '{ print "PROTOCOL\tDETAIL\t" $0 }' | tr -d '\r'
        exit 0
    fi
    printf '%s\n' "${TOOL_OUTPUT}"
CONTAINER_SCRIPT
    )"
fi

if grep -Eq $'^PROTOCOL\t(BUILD|TOOL)-FAILED' <<<"${SCAN_OUTPUT_STRING}"; then
    printf '%s\n' "${SCAN_OUTPUT_STRING}" | grep $'^PROTOCOL\tDETAIL\t' | cut -f3- || true
    fail "the comparator under .dev/validate/typecheck/vulnmodule did not build or did not run (its last lines are above) — the band cannot answer, and reporting success here would mean it silently contributed nothing"
fi

SCANNED_COUNT_NUMBER="$(printf '%s\n' "${SCAN_OUTPUT_STRING}" | grep -c $'\tSCANNED\t' || true)"
ERROR_LINE_LIST_STRING="$(printf '%s\n' "${SCAN_OUTPUT_STRING}" | grep $'\tERROR\t' || true)"
HIT_LINE_LIST_STRING="$(printf '%s\n' "${SCAN_OUTPUT_STRING}" | grep $'\tHIT\t' || true)"

if [[ "" != "${ERROR_LINE_LIST_STRING}" ]]; then
    printf '%s\n' "${ERROR_LINE_LIST_STRING}"
    fail "the build list could not be read for: $(printf '%s\n' "${ERROR_LINE_LIST_STRING}" | cut -f1 | sort -u | tr '\n' ' ')"
fi

if [[ "${SCANNED_COUNT_NUMBER}" -ne "${#MODULE_RELATIVE_PATH_LIST[@]}" ]]; then
    fail "compared ${SCANNED_COUNT_NUMBER} of ${#MODULE_RELATIVE_PATH_LIST[@]} modules — a module that vanished from the comparison is not a clean module"
fi

if [[ "true" = "${REPORT_BOOLEAN}" ]]; then
    if [[ "" = "${HIT_LINE_LIST_STRING}" ]]; then
        info "no built version inside an affected range in any of the ${SCANNED_COUNT_NUMBER} modules"
        exit 0
    fi
    printf '%s\n' "${HIT_LINE_LIST_STRING}" | while IFS=$'\t' read -r MODULE_PATH_STRING _ DEPENDENCY_PATH_STRING DEPENDENCY_VERSION_STRING FINDING_ID_STRING FIXED_VERSION_STRING PLATFORM_LIST_STRING; do
        printf '%s ~ %s ~ %s@%s ~ fixed in %s%s\n' "${MODULE_PATH_STRING}" "${FINDING_ID_STRING}" "${DEPENDENCY_PATH_STRING}" "${DEPENDENCY_VERSION_STRING}" "${FIXED_VERSION_STRING:-no version}" "${PLATFORM_LIST_STRING:+, only on ${PLATFORM_LIST_STRING}}"
    done
    exit 0
fi

# the baseline rows: module ~ advisory ~ dependency@version ~ reason, reason mandatory, no wildcards
BASELINE_KEY_LIST=()
if [[ -f "${BASELINE_FILE_PATH}" ]]; then
    while IFS= read -r BASELINE_LINE_STRING; do
        case "${BASELINE_LINE_STRING}" in
            ''|'#'*) continue ;;
        esac
        BASELINE_MODULE_STRING="$(printf '%s' "${BASELINE_LINE_STRING}" | cut -d'~' -f1 | sed 's/^ *//; s/ *$//')"
        BASELINE_FINDING_STRING="$(printf '%s' "${BASELINE_LINE_STRING}" | cut -d'~' -f2 | sed 's/^ *//; s/ *$//')"
        BASELINE_DEPENDENCY_STRING="$(printf '%s' "${BASELINE_LINE_STRING}" | cut -d'~' -f3 | sed 's/^ *//; s/ *$//')"
        BASELINE_REASON_STRING="$(printf '%s' "${BASELINE_LINE_STRING}" | cut -d'~' -f4- | sed 's/^ *//; s/ *$//')"
        if [[ "" = "${BASELINE_MODULE_STRING}" || "" = "${BASELINE_FINDING_STRING}" || "" = "${BASELINE_DEPENDENCY_STRING}" || "" = "${BASELINE_REASON_STRING}" ]]; then
            fail "malformed baseline line (module ~ advisory ~ dependency@version ~ reason, all mandatory): ${BASELINE_LINE_STRING}"
        fi
        case "${BASELINE_DEPENDENCY_STRING}" in
            *@*) ;;
            *) fail "the third field names no version (dependency@version): ${BASELINE_LINE_STRING}" ;;
        esac
        case "${BASELINE_MODULE_STRING}${BASELINE_FINDING_STRING}${BASELINE_DEPENDENCY_STRING}" in
            *'*'*) fail "wildcard refused in baseline line: ${BASELINE_LINE_STRING}" ;;
        esac
        # a row of a discovered module this run does not compare is neither new nor stale here; a row naming no
        # discovered module is compared whatever was asked, so it fails as stale on every run
        if grep -Fxq -- "${BASELINE_MODULE_STRING}" <<<"${DISCOVERED_MODULE_LIST_STRING}" && ! grep -Fxq -- "${BASELINE_MODULE_STRING}" <<<"${SELECTED_MODULE_LIST_STRING}"; then
            continue
        fi
        BASELINE_KEY_LIST+=("${BASELINE_MODULE_STRING}"$'\t'"${BASELINE_FINDING_STRING}"$'\t'"${BASELINE_DEPENDENCY_STRING}")
    done < "${BASELINE_FILE_PATH}"
fi

FOUND_KEY_LIST_STRING="$(printf '%s\n' "${HIT_LINE_LIST_STRING}" | awk -F'\t' 'NF >= 5 { print $1 "\t" $5 "\t" $3 "@" $4 }' | sort -u)"

NEW_HIT_LIST_STRING=""
while IFS= read -r FOUND_KEY_STRING; do
    if [[ "" = "${FOUND_KEY_STRING}" ]]; then
        continue
    fi
    FOUND_IN_BASELINE_BOOLEAN="false"
    for BASELINE_KEY_STRING in ${BASELINE_KEY_LIST[@]+"${BASELINE_KEY_LIST[@]}"}; do
        if [[ "${FOUND_KEY_STRING}" = "${BASELINE_KEY_STRING}" ]]; then
            FOUND_IN_BASELINE_BOOLEAN="true"
            break
        fi
    done
    if [[ "false" = "${FOUND_IN_BASELINE_BOOLEAN}" ]]; then
        NEW_HIT_LIST_STRING="${NEW_HIT_LIST_STRING}${FOUND_KEY_STRING}"$'\n'
    fi
done <<<"${FOUND_KEY_LIST_STRING}"

STALE_ROW_LIST_STRING=""
for BASELINE_KEY_STRING in ${BASELINE_KEY_LIST[@]+"${BASELINE_KEY_LIST[@]}"}; do
    if ! grep -Fxq "${BASELINE_KEY_STRING}" <<<"${FOUND_KEY_LIST_STRING}"; then
        STALE_ROW_LIST_STRING="${STALE_ROW_LIST_STRING}${BASELINE_KEY_STRING}"$'\n'
    fi
done

FOUND_COUNT_NUMBER=0
if [[ "" != "${FOUND_KEY_LIST_STRING}" ]]; then
    FOUND_COUNT_NUMBER="$(printf '%s\n' "${FOUND_KEY_LIST_STRING}" | grep -c . || true)"
fi

info "${SCANNED_COUNT_NUMBER} of $(grep -c . <<<"${DISCOVERED_MODULE_LIST_STRING}") discovered module(s) compared: ${FOUND_COUNT_NUMBER} built version(s) inside an affected range, ${#BASELINE_KEY_LIST[@]} baseline row(s)"

FAILED_BOOLEAN="false"

if [[ "" != "${NEW_HIT_LIST_STRING}" ]]; then
    FAILED_BOOLEAN="true"
    while IFS=$'\t' read -r MODULE_PATH_STRING FINDING_ID_STRING DEPENDENCY_STRING; do
        if [[ "" = "${MODULE_PATH_STRING}" ]]; then
            continue
        fi
        FIXED_VERSION_STRING="$(printf '%s\n' "${HIT_LINE_LIST_STRING}" | awk -F'\t' -v module="${MODULE_PATH_STRING}" -v finding="${FINDING_ID_STRING}" -v dependency="${DEPENDENCY_STRING}" '$1 == module && $5 == finding && $3 "@" $4 == dependency { print $6; exit }')"
        PLATFORM_LIST_STRING="$(printf '%s\n' "${HIT_LINE_LIST_STRING}" | awk -F'\t' -v module="${MODULE_PATH_STRING}" -v finding="${FINDING_ID_STRING}" -v dependency="${DEPENDENCY_STRING}" '$1 == module && $5 == finding && $3 "@" $4 == dependency { print $7; exit }')"
        println "new built version inside an affected range: ${DEPENDENCY_STRING} in ${MODULE_PATH_STRING}, ${FINDING_ID_STRING} (https://pkg.go.dev/vuln/${FINDING_ID_STRING}), fixed in ${FIXED_VERSION_STRING:-no version}${PLATFORM_LIST_STRING:+, only on ${PLATFORM_LIST_STRING}}"
    done <<<"${NEW_HIT_LIST_STRING}"
fi

if [[ "" != "${STALE_ROW_LIST_STRING}" ]]; then
    FAILED_BOOLEAN="true"
    while IFS=$'\t' read -r MODULE_PATH_STRING FINDING_ID_STRING DEPENDENCY_STRING; do
        if [[ "" = "${MODULE_PATH_STRING}" ]]; then
            continue
        fi
        println "stale baseline row: ${FINDING_ID_STRING} on ${DEPENDENCY_STRING} in ${MODULE_PATH_STRING} no longer occurs — the row has to go"
    done <<<"${STALE_ROW_LIST_STRING}"
fi

if [[ "true" = "${FAILED_BOOLEAN}" ]]; then
    fail "the built versions and the baseline disagree — raise the version to the one that fixes it or file it with a reason, and delete every stale row"
fi

success "every built version inside an affected range is filed in the baseline with a reason, and every baseline row still occurs"
