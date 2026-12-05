package main

import (
    "os"
    "strings"
    "testing"
)

/* the stack scripts (one per major, stack-v1.sh … stack-v4.sh) are bash dev tooling with no runtime harness in this repo, so these tests read the scripts and assert on their TEXT: the helper each section has to call, the order two guards have to sit in, the diagnostic a failure path has to name. That is a structural guarantee, not a behavioural one — nothing here runs a stack script, so a script that keeps the shape and loses the effect still passes. Executing the checks needs the whole compose stack and is run.sh's and the stack scripts' own job; what these tests buy is that a later edit cannot quietly drop the shape those checks depend on. */
func readStackScript(t *testing.T) string {
    t.Helper()

    return readStackScriptOfMajor(t, "3")
}

func readStackScriptOfMajor(t *testing.T, major string) string {
    t.Helper()

    name := "stack-v" + major + ".sh"

    content, readErr := os.ReadFile(name)
    if nil != readErr {
        t.Fatalf("read %s: %v", name, readErr)
    }

    return executableText(string(content))
}

var stackScriptMajors = []string{"1", "2", "3", "4"}

func readCommonScript(t *testing.T) string {
    t.Helper()

    content, readErr := os.ReadFile("common.sh")
    if nil != readErr {
        t.Fatalf("read common.sh: %v", readErr)
    }

    return executableText(string(content))
}

/* executableText drops the comment lines before anything is searched. Every assertion below looks for a literal, and a literal reads the same commented out as it does live: without this, commenting a check out — the cheapest way to disable one — leaves each of these tests green. Blank lines take the comments' place so the line-order assertions still see the region they expect. */
func executableText(source string) string {
    lines := strings.Split(source, "\n")

    for index, line := range lines {
        if true == strings.HasPrefix(strings.TrimSpace(line), "#") {
            lines[index] = ""
        }
    }

    return strings.Join(lines, "\n")
}

/* section_end takes its status as a literal argument, so a check script that calls it directly prints whatever banner it was written with — green over a section that ran a check_fail. The status has to be derived from what the section's checks did, which is what check_section_end does: it snapshots the failure counter at the start and compares against it at the end. A literal status anywhere on that path is the defect. */
func TestStackScript_SectionBannersReportTheStatusTheirChecksEarned(t *testing.T) {
    for _, major := range stackScriptMajors {
        assertStackScriptDerivesItsBanners(t, major, readStackScriptOfMajor(t, major))
    }
}

func assertStackScriptDerivesItsBanners(t *testing.T, major string, script string) {
    t.Helper()

    for _, line := range strings.Split(script, "\n") {
        trimmed := strings.TrimSpace(line)

        if false == strings.HasPrefix(trimmed, "section_start ") && false == strings.HasPrefix(trimmed, "section_end ") {
            continue
        }

        t.Fatalf(
            "stack-v%s.sh: check sections must open with check_section_start and close with check_section_end (section_end takes the status as a literal, which is how a section that failed a check still printed a green banner): %q",
            major,
            trimmed,
        )
    }

    if false == strings.Contains(script, "check_section_end ") {
        t.Fatalf("stack-v%s.sh must close its sections with check_section_end", major)
    }

    /* counted at column zero: an early-exit branch closes its section indented before it leaves, beside the top-level close */
    if strings.Count(script, "\ncheck_section_start ") != strings.Count(script, "\ncheck_section_end ") {
        t.Fatalf("stack-v%s.sh: every section the script opens must be closed by check_section_end", major)
    }

    common := readCommonScript(t)

    if false == strings.Contains(common, "CHECK_SECTION_FAILURE_BASELINE_INTEGER=\"${CHECK_FAILURE_COUNT_INTEGER}\"") {
        t.Fatal("check_section_start must snapshot the failure counter, or the section end has nothing to compare against")
    }

    if false == strings.Contains(common, "if [[ ${CHECK_FAILURE_COUNT_INTEGER} -gt ${CHECK_SECTION_FAILURE_BASELINE_INTEGER} ]]; then") {
        t.Fatal("check_section_end must compare the failure counter against the section's baseline to choose its status")
    }

    if false == strings.Contains(common, "STATUS_STRING=\"failure\"") {
        t.Fatal("check_section_end must be able to report a failure status")
    }

    /* the derivation above is worth nothing if the derived value is not what reaches the banner: every literal this test greps for survives a check_section_end that hands section_end a hardcoded status, so the call itself has to be pinned — the status argument must be the variable, and no call on this path may carry a status literal at all */
    if false == strings.Contains(common, "section_end \"${TITLE_STRING}\" \"${STATUS_STRING}\"") {
        t.Fatal("check_section_end must hand section_end the status it derived, not a literal")
    }

    for _, line := range append(strings.Split(common, "\n"), strings.Split(script, "\n")...) {
        trimmed := strings.TrimSpace(line)
        if false == strings.Contains(trimmed, "section_end ") {
            continue
        }

        if true == strings.Contains(trimmed, "\"success\"") || true == strings.Contains(trimmed, "\"failure\"") {
            t.Fatalf(
                "stack-v%s.sh: a section end on the check path must never be given a literal status — it is the derived one or nothing: %q",
                major,
                trimmed,
            )
        }
    }
}

/* no assertion can notice its own absence: with the checks uncounted, deleting an entire block ends the run in ALL STACK CHECKS PASSED, simply doing less. The script therefore declares how many checks a complete run executes and finish_checks compares that against the number that actually ran. */
func TestStackScript_AssertsTheExpectedCheckCount(t *testing.T) {
    for _, major := range stackScriptMajors {
        script := readStackScriptOfMajor(t, major)

        if false == strings.Contains(script, "EXPECTED_CHECK_COUNT_INTEGER=") {
            t.Fatalf("stack-v%s.sh must declare the number of checks a complete run executes", major)
        }

        if false == strings.Contains(script, "finish_checks \"stack v"+major+"\" \"${EXPECTED_CHECK_COUNT_INTEGER}\"") {
            t.Fatalf("stack-v%s.sh: finish_checks must be handed the expected check count, or the declaration asserts nothing", major)
        }
    }

    common := readCommonScript(t)

    if false == strings.Contains(common, "CHECK_EXECUTED_COUNT_INTEGER=\"$((CHECK_EXECUTED_COUNT_INTEGER + 1))\"") {
        t.Fatal("check_pass and check_fail must count the checks they executed")
    }

    if false == strings.Contains(common, "${EXPECTED_COUNT_INTEGER} -ne ${CHECK_EXECUTED_COUNT_INTEGER}") {
        t.Fatal("finish_checks must compare the expected count against the executed count")
    }

    /* the message names both numbers, so the count to move to is in the failure itself */
    if false == strings.Contains(common, "expected ${EXPECTED_COUNT_INTEGER}") ||
        false == strings.Contains(common, "executed ${CHECK_EXECUTED_COUNT_INTEGER}") {
        t.Fatal("the count mismatch must report both the executed and the expected number")
    }
}

/* the password negative in the secrets section asserts that an entry does NOT carry a value. An entry that is missing entirely — renamed parameter, crashed debug:parameters, dead docker exec — carries nothing either and satisfies it on an empty string, so it has to establish the entry exists before concluding anything from its content. The dsn pair is the other shape: the parameter was removed, so its guard asserts the ABSENCE (over a dump the password check has just proved non-empty), and the tcp( negative that follows it runs over the whole dump, not over the entry — the pair is pinned so the absence check keeps standing after the non-empty proof it leans on. */
func TestStackScript_SecretNegativesRequireANonEmptyEntry(t *testing.T) {
    script := readStackScript(t)

    /* the section markers, not the bare titles: a title on its own also names the section banner and the header listing, so only the check_section_start call delimits the executable region */
    sectionIndex := strings.Index(script, "check_section_start \"PARAMETER SECRETS\"")
    if -1 == sectionIndex {
        t.Fatal("could not locate the parameter-secrets section")
    }

    endIndex := strings.Index(script[sectionIndex:], "check_section_start \"OPTIONAL ENV KEY\"")
    if -1 == endIndex {
        t.Fatal("could not locate the end of the parameter-secrets section")
    }

    region := script[sectionIndex : sectionIndex+endIndex]

    for _, testCase := range []struct {
        guard    string
        negative string
        name     string
        reason   string
    }{
        {guard: "[[ \"\" = \"${MYSQL_PASSWORD_ENTRY_STRING}\" ]]", negative: "grep -q 'melody'", name: "MYSQL_PASSWORD raw-credential", reason: "the non-empty guard must precede (and short-circuit) the negative"},
        {guard: "[[ \"\" = \"${DSN_ENTRY_STRING}\" ]]", negative: "grep -q 'tcp('", name: "assembled-dsn", reason: "the absence check of the removed parameter must precede the dump-wide negative, after the password entry proved the dump non-empty"},
    } {
        guardIndex := strings.Index(region, testCase.guard)
        negativeIndex := strings.Index(region, testCase.negative)

        if -1 == guardIndex {
            t.Fatalf("could not locate the %s guard", testCase.name)
        }
        if -1 == negativeIndex {
            t.Fatalf("could not locate the %s negative", testCase.name)
        }
        if guardIndex >= negativeIndex {
            t.Fatalf("%s: %s", testCase.name, testCase.reason)
        }
    }
}

/* the V1 debug section carries the same leak negative for APP_API_TOKEN, under the same rule: an absent entry carries no credential either, so the presence guard must short-circuit the negative. */
func TestStackScript_V1SecretNegativeRequiresANonEmptyEntry(t *testing.T) {
    script := readStackScriptOfMajor(t, "1")

    sectionIndex := strings.Index(script, "check_section_start \"V1 DEBUG COMMANDS\"")
    if -1 == sectionIndex {
        t.Fatal("could not locate the v1 debug-commands section")
    }

    endIndex := strings.Index(script[sectionIndex:], "check_section_start \"V1 COMMAND OUTPUT ENVELOPE\"")
    if -1 == endIndex {
        t.Fatal("could not locate the end of the v1 debug-commands section")
    }

    region := script[sectionIndex : sectionIndex+endIndex]

    guardIndex := strings.Index(region, "[[ \"\" = \"${V1_API_TOKEN_ENTRY_STRING}\" ]]")
    negativeIndex := strings.Index(region, "grep -q 'example-api-token'")

    if -1 == guardIndex {
        t.Fatal("the APP_API_TOKEN negative must first assert the entry is non-empty, or a missing entry passes it")
    }
    if -1 == negativeIndex {
        t.Fatal("could not locate the APP_API_TOKEN leak negative")
    }
    if guardIndex >= negativeIndex {
        t.Fatal("the non-empty guard must precede (and short-circuit) the APP_API_TOKEN negative")
    }
}

/* the V2 debug section carries the same leak negative over the same credential, so it is held to the same rule as its v1 sibling rather than trusted to have been copied correctly. */
func TestStackScript_V2SecretNegativeRequiresANonEmptyEntry(t *testing.T) {
    script := readStackScriptOfMajor(t, "2")

    sectionIndex := strings.Index(script, "check_section_start \"V2 DEBUG COMMANDS\"")
    if -1 == sectionIndex {
        t.Fatal("could not locate the v2 debug-commands section")
    }

    endIndex := strings.Index(script[sectionIndex:], "check_section_start \"V2 COMMAND OUTPUT ENVELOPE\"")
    if -1 == endIndex {
        t.Fatal("could not locate the end of the v2 debug-commands section")
    }

    region := script[sectionIndex : sectionIndex+endIndex]

    guardIndex := strings.Index(region, "[[ \"\" = \"${V2_API_TOKEN_ENTRY_STRING}\" ]]")
    negativeIndex := strings.Index(region, "grep -q 'example-api-token'")

    if -1 == guardIndex {
        t.Fatal("the APP_API_TOKEN negative must first assert the entry is non-empty, or a missing entry passes it")
    }
    if -1 == negativeIndex {
        t.Fatal("could not locate the APP_API_TOKEN leak negative")
    }
    if guardIndex >= negativeIndex {
        t.Fatal("the non-empty guard must precede (and short-circuit) the APP_API_TOKEN negative")
    }
}

/* on a cold go build cache the holder outruns the marker-wait budget; the exclusive section must emit a distinct holder-marker-timeout diagnostic and NOT launch the contender, so a build delay is never misreported as a mutual-exclusion violation the lock never committed. */
func TestStackScript_ExclusiveMarkerTimeoutFailsLoudly(t *testing.T) {
    script := readStackScript(t)

    if false == strings.Contains(script, "holder_marker_timeout=1") {
        t.Fatal("the exclusive section must emit a distinct holder_marker_timeout diagnostic when the start marker never appears within the wait budget")
    }

    if false == strings.Contains(script, "never printed the start marker") {
        t.Fatal("the exclusive section must fail with a distinct 'holder never printed the start marker' message instead of the mutual-exclusion assertions")
    }

    /* the timeout branch must guard the exclusivity assertions, so an empty holder log does not trip them */
    timeoutGuardIndex := strings.Index(script, "grep -q 'holder_marker_timeout=1'")
    startedCountIndex := strings.Index(script, "STARTED_COUNT_INTEGER=")
    if -1 == timeoutGuardIndex || -1 == startedCountIndex {
        t.Fatal("could not locate the timeout guard and the started-count assertion")
    }
    if timeoutGuardIndex >= startedCountIndex {
        t.Fatal("the holder-marker-timeout guard must precede (and short-circuit) the mutual-exclusion assertions")
    }
}

/* a prior run killed before its EXIT trap ran leaves MELODY_PROCESS_ROLE=web in .env.local on the repo bind mount; the default-role check must clear it first (mirroring the rm -f hygiene the other sections use) so a stale role cannot poison the default-role assertion. */
func TestStackScript_ProcessRoleClearsStaleEnvLocalBeforeDefaultCheck(t *testing.T) {
    script := readStackScript(t)

    trapMarker := "trap restore_example_env_local EXIT"
    trapIndex := strings.Index(script, trapMarker)
    if -1 == trapIndex {
        t.Fatal("could not locate the process-role EXIT trap")
    }

    defaultCheckIndex := strings.Index(script, "DEFAULT_ROLE_STRING=")
    if -1 == defaultCheckIndex {
        t.Fatal("could not locate the default-role check")
    }

    /* the cleanup call has to sit strictly between arming the trap and the first default-role probe: anywhere later and the probe has already read whatever role the previous run left behind */
    region := script[trapIndex+len(trapMarker) : defaultCheckIndex]
    if false == strings.Contains(region, "restore_example_env_local") {
        t.Fatal("the default-role check must clear a stale .env.local (call restore_example_env_local) before probing the role")
    }
}

/* the message-bus check proves the dispatch went to the async transport by reading the handler's marker BEFORE the consumer runs: it must not have grown. Drop that middle reading and the section still goes green against a bus that handles every message inline — the +1 after the consume would simply be a message the drain missed. The drain itself is load-bearing for the same reason, so both readings and the drain are pinned here. */
func TestStackScript_MessageBusProvesTheDispatchWasNotHandledInline(t *testing.T) {
    script := readStackScript(t)

    drainIndex := strings.Index(script, "--transport async --limit 0")
    if -1 == drainIndex {
        t.Fatal("the message-bus section must drain the queue with an unlimited consume before it measures anything")
    }

    beforeIndex := strings.Index(script, "before_handled=")
    inlineIndex := strings.Index(script, "inline_handled=")
    afterIndex := strings.Index(script, "after_handled=")
    if -1 == beforeIndex || -1 == inlineIndex || -1 == afterIndex {
        t.Fatal("the message-bus section must read the handler marker before the dispatch, after the dispatch and after the consume")
    }

    /* the drain has to precede the baseline, or the baseline counts a message an earlier run left behind */
    if drainIndex >= beforeIndex {
        t.Fatal("the queue drain must run before the baseline marker reading")
    }
    if beforeIndex >= inlineIndex || inlineIndex >= afterIndex {
        t.Fatal("the three marker readings must appear in order: baseline, post-dispatch, post-consume")
    }

    if false == strings.Contains(script, "handled inline") {
        t.Fatal("the message-bus section must fail with a distinct 'handled inline' diagnostic when the marker grew during the http dispatch")
    }
}

/* `timeout go run .` signals go run and ORPHANS the compiled binary it started, leaving a consumer that keeps eating messages out of the queue for the rest of the session — which then stands in for the message this check dispatched. Both consumers must therefore run in their own process group and be signalled as a group. */
func TestStackScript_MessageBusConsumersAreSignalledAsAProcessGroup(t *testing.T) {
    script := readStackScript(t)

    sectionIndex := strings.Index(script, "MESSAGE BUS ASYNC TRANSPORT")
    if -1 == sectionIndex {
        t.Fatal("could not locate the message-bus section")
    }

    endIndex := strings.Index(script[sectionIndex:], "ENCRYPT FACTORY COMMAND")
    if -1 == endIndex {
        t.Fatal("could not locate the end of the message-bus section")
    }

    region := script[sectionIndex : sectionIndex+endIndex]

    /* the prose above the check explains WHY timeout is unusable here, and readStackScript has already dropped it — otherwise the explanation itself would trip the assertion it exists to justify */
    for _, line := range strings.Split(region, "\n") {
        trimmed := strings.TrimSpace(line)

        if true == strings.Contains(trimmed, "timeout ") {
            t.Fatalf(
                "the message-bus consumers must not be bounded with timeout (it signals go run and orphans the compiled child, which then keeps consuming the queue): %q",
                trimmed,
            )
        }
    }
    /* every background launch is checked, not the region as a whole. A `strings.Contains` over the region is satisfied by the first consumer's guard and says nothing about the second — and the second is the long one, the very consumer the prose above describes as orphaning itself and going on eating the queue. Removing `set -m` from it alone left the old assertion green. */
    regionLineList := strings.Split(region, "\n")

    launchCountInteger := 0
    for lineIndex, line := range regionLineList {
        trimmed := strings.TrimSpace(line)

        if false == strings.Contains(trimmed, "melody:messagebus:consume") || false == strings.HasSuffix(trimmed, "&") {
            continue
        }

        launchCountInteger = launchCountInteger + 1

        precedingIndex := lineIndex - 1
        for 0 <= precedingIndex {
            preceding := strings.TrimSpace(regionLineList[precedingIndex])
            if "" != preceding && false == strings.HasPrefix(preceding, "#") {
                break
            }
            precedingIndex = precedingIndex - 1
        }

        if 0 > precedingIndex || "set -m" != strings.TrimSpace(regionLineList[precedingIndex]) {
            t.Fatalf(
                "the consumer started at %q is not preceded by set -m, so it does not get its own process group and the compiled child it leaves behind cannot be signalled",
                trimmed,
            )
        }
    }

    if 2 > launchCountInteger {
        t.Fatalf("expected the drain and the consume consumers to be started as background jobs, found %d", launchCountInteger)
    }

    if launchCountInteger > strings.Count(region, "kill -TERM -- -") {
        t.Fatalf(
            "%d consumers are started but only %d process-group terminations are issued; each must be terminated by group, not by the go run pid alone",
            launchCountInteger,
            strings.Count(region, "kill -TERM -- -"),
        )
    }
}

/* the teardown-budget section is the only consumer of MELODY_TEARDOWN_TIMEOUT end to end: it declares the value itself, in the .env.local of the binary it builds, and reads the declared figure back off whichever record the race between the shield's two clocks leaves — the abandon line or the container close's record. Drop the declaration and the section measures the default; drop the 1ms arm and a reader that ignores the declared value stays green on the 0s arm alone, which exits zero either way; pin one record alone and the check is red one run in three. The exit statuses are matched as whole lines, since a killed teardown's 137 carries the digit 1 too. */
func TestStackScript_TeardownBudgetSectionDeclaresTheValueAndReadsItBack(t *testing.T) {
    script := readStackScript(t)

    sectionIndex := strings.Index(script, "check_section_start \"TEARDOWN BUDGET\"")
    if -1 == sectionIndex {
        t.Fatal("could not locate the teardown-budget section")
    }
    endIndex := strings.Index(script[sectionIndex:], "check_section_end \"TEARDOWN BUDGET\"")
    if -1 == endIndex {
        t.Fatal("could not locate the end of the teardown-budget section")
    }
    section := script[sectionIndex : sectionIndex+endIndex]

    for _, required := range []string{
        "MELODY_TEARDOWN_TIMEOUT=%s",
        "for BUDGET in 1ms 0s; do",
        "grep -qx 'exit_1ms=1'",
        "grep -qx 'abandoned_names_1ms_1ms=1' <<<\"${TEARDOWN_OUTPUT_STRING}\" || ",
        "grep -qx 'close_cut_under_a_millisecond_1ms=1'",
        "grep -qx 'exit_0s=0'",
        "MELODY_HTTP_ADDRESS=:18084",
    } {
        if false == strings.Contains(section, required) {
            t.Fatalf("the teardown-budget section must carry %q", required)
        }
    }
}

/* the ownership line names the application, and the only band that can prove the sweep keeps two applications apart is one that runs two: the crontab-no-user section builds a NEIGHBOUR from the example, declaring another cli name in the .env.local of the binary it builds (the process environment is ignored by design), writes its crontab beside the example's, plants a file carrying the bare marker an earlier release wrote, and reads all three survivors back from the directory after the example sweeps. Drop the neighbour's name and the two binaries are one application again, whose sweep legitimately empties the other file; drop the bare-marker plant and the legacy arm is vacuous; read the sweep's report instead of the files and a sweep that reports nothing and empties everything stays green. The lines are matched whole (-x), since the bare marker is a prefix of every named line. */
func TestStackScript_CronPruneSectionRunsASecondApplicationAndReadsTheSurvivorsBack(t *testing.T) {
    script := readStackScript(t)

    sectionIndex := strings.Index(script, "check_section_start \"CRON CRONTAB-NO-USER TEMPLATE\"")
    if -1 == sectionIndex {
        t.Fatal("could not locate the crontab-no-user section")
    }
    endIndex := strings.Index(script[sectionIndex:], "check_section_end \"CRON CRONTAB-NO-USER TEMPLATE\"")
    if -1 == endIndex {
        t.Fatal("could not locate the end of the crontab-no-user section")
    }
    section := script[sectionIndex : sectionIndex+endIndex]

    for _, required := range []string{
        "grep -qxF '# owned by melody:cron:generate for melody-example'",
        "MELODY_CLI_NAME=melody-example-neighbour",
        "./example-neighbour melody:cron:generate --out /tmp/cron-prune-band/neighbour.crontab",
        "# owned by melody:cron:generate\\n#\\n*/5 * * * * root /usr/local/bin/legacy-job",
        "grep -qxF '# owned by melody:cron:generate for melody-example-neighbour' /tmp/cron-prune-band/neighbour.crontab",
        "grep -qx 'neighbour_intact=1'",
        "grep -qxF '# owned by melody:cron:generate' /tmp/cron-prune-band/legacy.crontab",
        "grep -qx 'legacy_intact=1'",
        "grep -qxF '# owned by melody:cron:generate for melody-example' /tmp/cron-prune-band/stale.crontab",
        "grep -qx 'own_stale_emptied=1'",
    } {
        if false == strings.Contains(section, required) {
            t.Fatalf("the crontab-no-user section must carry %q", required)
        }
    }
}

/* the raw-credential negative passes on an empty dump, so it has to stand behind the proof that the dump holds the entries */
func TestStackV4Script_SecretNegativeRequiresANonEmptyDump(t *testing.T) {
    script := readStackScriptOfMajor(t, "4")

    guard := strings.Index(script, "if [[ \"\" != \"${V4_SECRETS_JSON_STRING}\" ]] && grep -q '\"environmentKey\":\"APP_JWT_SECRET\"'")
    negative := strings.Index(script, "check_pass \"no raw credential of the example's .env appears anywhere in the dump\"")
    refusal := strings.Index(script, "check_fail \"debug:parameters printed no dump to inspect for a raw credential")

    if 0 > guard || 0 > negative || 0 > refusal {
        t.Fatal("the raw-credential negative must be guarded by a non-empty dump and fail when there is none")
    }

    if false == (guard < negative && negative < refusal) {
        t.Fatal("the non-empty guard must come before the negative it protects, and its else branch must fail")
    }
}
