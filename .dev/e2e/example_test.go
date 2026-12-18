package main

import (
    "net/http"
    "os"
    "regexp"
    "strconv"
    "strings"
    "testing"
)

/* an UNSET MELODY_E2E_MAJORS must mean every major: the project's convention is that a default run is the full run, and a default that quietly resolved to v3 alone is exactly the gap these sections exist to close. */
func TestExampleMajorList_UnsetCoversEveryMajor(t *testing.T) {
    /* Setenv arms the cleanup that restores whatever the run was started with; Unsetenv then exercises the LookupEnv fallback the default depends on */
    t.Setenv(exampleMajorListVariable, exampleMajorListDefault)
    if unsetErr := os.Unsetenv(exampleMajorListVariable); nil != unsetErr {
        t.Fatalf("unset %s: %v", exampleMajorListVariable, unsetErr)
    }

    majors := exampleMajorList()
    if len(exampleMajorCatalog) != len(majors) {
        t.Fatalf("an unset %s must cover all %d majors, got %d", exampleMajorListVariable, len(exampleMajorCatalog), len(majors))
    }

    for index, major := range majors {
        if exampleMajorCatalog[index].number != major.number {
            t.Fatalf("major %d of the default list is %d, wanted %d", index, major.number, exampleMajorCatalog[index].number)
        }
    }
}

/* an EMPTY value is the opt-out, the same clear-to-skip contract the backend variables follow; the caller announces the skip, so the list itself has to come back empty rather than fall back to the default. */
func TestExampleMajorList_EmptyValueSelectsNothing(t *testing.T) {
    t.Setenv(exampleMajorListVariable, "")

    if majors := exampleMajorList(); 0 != len(majors) {
        t.Fatalf("an empty %s must select no major, got %d", exampleMajorListVariable, len(majors))
    }
}

func TestExampleMajorList_AcceptsSpaceCommaAndVPrefixedEntries(t *testing.T) {
    t.Setenv(exampleMajorListVariable, " v1,3 ")

    majors := exampleMajorList()
    if 2 != len(majors) {
        t.Fatalf("wanted 2 majors from %q, got %d", " v1,3 ", len(majors))
    }
    if 1 != majors[0].number || 3 != majors[1].number {
        t.Fatalf("wanted majors 1 and 3, got %d and %d", majors[0].number, majors[1].number)
    }
}

/* the ports have to stay distinct from each other, from the :8080 the dev container supervises and from every port the stack scripts' own checks bind, or two applications fight for one socket and the section that loses reports a boot failure that has nothing to do with the code under test. The scripts' ports are read from their executable lines rather than listed here, so a section that takes a new port is held to the rule without anyone remembering to add it, and no port serves two scripts. */
func TestExampleMajorCatalog_PortsAreDistinctAndReserved(t *testing.T) {
    seen := map[int]string{8080: "the supervised dev application"}

    for _, major := range stackScriptMajors {
        for _, match := range stackScriptPortPattern.FindAllStringSubmatch(readStackScriptOfMajor(t, major), -1) {
            port, parseErr := strconv.Atoi(match[1])
            if nil != parseErr {
                t.Fatalf("stack-v%s.sh: port %q: %v", major, match[1], parseErr)
            }

            owner := "stack-v" + major + ".sh"
            if previous, isTaken := seen[port]; true == isTaken && owner != previous {
                t.Fatalf("%s binds port %d, already %s's", owner, port, previous)
            }

            seen[port] = owner
        }
    }

    if 0 == len(seen) {
        t.Fatalf("no stack script port was found, the pattern no longer reads the scripts")
    }

    for _, major := range exampleMajorCatalog {
        if previous, isTaken := seen[major.port]; true == isTaken {
            t.Fatalf("major %s reuses port %d, already %s's", major.label, major.port, previous)
        }

        seen[major.port] = "major " + major.label
    }
}

/* stackScriptPortPattern reads a port the way the scripts bind and probe one: an address ending in :180NN */
var stackScriptPortPattern = regexp.MustCompile(`:(180[0-9]{2})\b`)

/* the command prints its boot log to stdout before the file logger exists, and those lines are json objects of their own; picking the FIRST decodable object would hand a log line to the decoder instead of the envelope, and under --format=json the envelope is a single line exactly like they are. */
func TestExampleJsonDocument_SkipsTheBootLogLines(t *testing.T) {
    output := strings.Join(
        []string{
            `{"message":"configuration defaults applied","level":"info"}`,
            `{"message":"configuration validated","level":"info"}`,
            `{"meta":{"command":"debug:router"},"data":{"total":23},"error":null}`,
        },
        "\n",
    )

    document := exampleJsonDocument(output)
    if false == strings.HasPrefix(document, `{"meta"`) {
        t.Fatalf("the envelope is the line carrying the meta key, got %q", document)
    }
    if true == strings.Contains(document, "configuration validated") {
        t.Fatalf("the boot log lines must not be part of the decoded document, got %q", document)
    }
}

/* the pretty document is still read, so a run driven with --format=json-pretty by hand reports what it found rather than a decode failure that reads like a broken command */
func TestExampleJsonDocument_StillReadsAPrettyPrintedEnvelope(t *testing.T) {
    output := strings.Join(
        []string{
            `{"message":"configuration validated","level":"info"}`,
            "{",
            `  "data": {"total": 23}`,
            "}",
        },
        "\n",
    )

    document := exampleJsonDocument(output)
    if false == strings.HasPrefix(document, "{\n  \"data\"") {
        t.Fatalf("the envelope must start at the pretty-printed opening brace, got %q", document)
    }
    if true == strings.Contains(document, "configuration validated") {
        t.Fatalf("the boot log lines must not be part of the decoded document, got %q", document)
    }
}

func TestExampleReportsPositiveCount(t *testing.T) {
    if false == exampleReportsPositiveCount("routes: 23\nservices: 23\n", "routes:") {
        t.Fatal("a positive count must be recognised")
    }
    if true == exampleReportsPositiveCount("routes: 0\n", "routes:") {
        t.Fatal("a zero count means an empty application and must NOT be recognised")
    }
    if true == exampleReportsPositiveCount("services: 23\n", "routes:") {
        t.Fatal("a missing label must not be satisfied by another one")
    }
}

/* the assertion reports the attribute by name, so an unset SameSite must never be printed as if the cookie carried one. */
func TestExampleSameSiteName(t *testing.T) {
    for sameSite, expected := range map[http.SameSite]string{
        http.SameSiteLaxMode:     "Lax",
        http.SameSiteStrictMode:  "Strict",
        http.SameSiteNoneMode:    "None",
        http.SameSiteDefaultMode: "Default",
    } {
        if name := exampleSameSiteName(sameSite); expected != name {
            t.Fatalf("SameSite %d rendered as %q, wanted %q", sameSite, name, expected)
        }
    }
}

/* fail() exits through os.Exit, which runs no deferred function: without this hook a started example process outlives the failing run and holds its port, so the NEXT run reports an occupied port instead of the failure that actually happened. */
func TestPushFailureCleanup_RunsRegisteredTeardownAndSkipsPopped(t *testing.T) {
    failureCleanupList = nil

    keptRan := false
    poppedRan := false

    _ = pushFailureCleanup(func() {
        keptRan = true
    })

    pop := pushFailureCleanup(func() {
        poppedRan = true
    })
    pop()

    runFailureCleanup()

    if false == keptRan {
        t.Fatal("a registered teardown must run before the process exits")
    }
    if true == poppedRan {
        t.Fatal("a teardown whose section finished cleanly must not run for a later, unrelated failure")
    }
    if 0 != len(failureCleanupList) {
        t.Fatalf("the cleanup list must be emptied after it ran, holds %d", len(failureCleanupList))
    }
}

/* the journal reader has to ask the database the application writes to, and the v1 example's journal moved
   from the shared scratch database into one of its own. The swap is what carries that, and it is pinned on
   values rather than only through the reader, because the shipped dsn carries a query the swap must not
   drop and a caller may hand it shapes the reader would answer wrongly without saying so. */
func TestExamplePostgresDsnSwapsTheDatabaseForTheMajorBeingDriven(t *testing.T) {
    v1, _ := exampleMajorByNumber(1)

    swapped := examplePostgresDsn(v1, "postgres://melody:melody@postgres:5432/melody_test?sslmode=disable")
    if "postgres://melody:melody@postgres:5432/melody_example_v1?sslmode=disable" != swapped {
        t.Fatalf("expected the database swapped and the query kept, got %q", swapped)
    }

    withoutQuery := examplePostgresDsn(v1, "postgres://melody:melody@postgres:5432/melody_test")
    if "postgres://melody:melody@postgres:5432/melody_example_v1" != withoutQuery {
        t.Fatalf("expected the database swapped with no query, got %q", withoutQuery)
    }
}

/* an empty dsn is how a caller says there is no database to reach, and the sections that receive it
   announce their out-of-band half as skipped; a dsn with no path is answered unchanged rather than
   repaired, because pointing a caller's configuration somewhere else silently is what hides a mistake. */
func TestExamplePostgresDsnLeavesWhatItCannotSwapAlone(t *testing.T) {
    v1, _ := exampleMajorByNumber(1)

    if "" != examplePostgresDsn(v1, "") {
        t.Fatal("expected an empty dsn to stay empty")
    }

    pathless := "postgres:melody"
    if pathless != examplePostgresDsn(v1, pathless) {
        t.Fatalf("expected a dsn with no path segment to be answered unchanged, got %q", examplePostgresDsn(v1, pathless))
    }
}
