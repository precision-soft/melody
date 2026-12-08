package cron

import (
    "errors"
    "fmt"
    "os"
    "path/filepath"
    "strings"
    "testing"

    "github.com/precision-soft/melody/v4/bound"
    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/exception"
)

func TestRunHonorsPerCommandLogFileNameOverride(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("custom:log", &testSchedule{Minute: "0", LogFileName: "explicit.log"}),
    }

    _, err := runGenerateCommand(
        t,
        commands,
        []string{
            "--out", outputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
        },
    )
    if nil != err {
        t.Fatalf("Run returned unexpected error: %v", err)
    }

    body, _ := os.ReadFile(outputPath)
    content := string(body)

    expectedRedirect := ">> '" + filepath.Join(tempDir, "logs", "explicit.log") + "' 2>&1"
    if false == strings.Contains(content, expectedRedirect) {
        t.Fatalf("expected per-command log file name override %q in:\n%s", expectedRedirect, content)
    }
}

func TestRunDefaultsLogFileNameFromSanitizedCommandName(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("ns:foo:bar", &testSchedule{Minute: "0"}),
    }

    _, err := runGenerateCommand(
        t,
        commands,
        []string{
            "--out", outputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
        },
    )
    if nil != err {
        t.Fatalf("Run returned unexpected error: %v", err)
    }

    body, _ := os.ReadFile(outputPath)
    content := string(body)

    expectedRedirect := ">> '" + filepath.Join(tempDir, "logs", "ns-foo-bar.log") + "' 2>&1"
    if false == strings.Contains(content, expectedRedirect) {
        t.Fatalf("expected sanitized log file name %q in:\n%s", expectedRedirect, content)
    }
}

func TestRunUsesPerCommandCommandOverride(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("wrapped:job", &testSchedule{
            Minute:  "0",
            Hour:    "5",
            Command: []string{"/usr/bin/nice", "-n", "10", "/opt/melody/app", "wrapped:job", "--flag=val"},
        }),
    }

    _, err := runGenerateCommand(
        t,
        commands,
        []string{
            "--out", outputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
        },
    )
    if nil != err {
        t.Fatalf("Run returned unexpected error: %v", err)
    }

    body, _ := os.ReadFile(outputPath)
    content := string(body)

    expectedLine := "0 5 * * * deploy /usr/bin/nice -n 10 /opt/melody/app wrapped:job --flag=val >> '"
    if false == strings.Contains(content, expectedLine) {
        t.Fatalf("expected custom Command line %q in:\n%s", expectedLine, content)
    }

    if true == strings.Contains(content, " /usr/local/bin/fakeapp wrapped:job ") {
        t.Fatalf("default binary must be ignored when Schedule.Command is set; got:\n%s", content)
    }
}

func TestRunDisablesLogRedirectionWhenLogDisabled(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("quiet:job", &testSchedule{
            Minute:      "0",
            Hour:        "4",
            LogDisabled: true,
        }),
    }

    _, err := runGenerateCommand(
        t,
        commands,
        []string{
            "--out", outputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
        },
    )
    if nil != err {
        t.Fatalf("Run returned unexpected error: %v", err)
    }

    body, _ := os.ReadFile(outputPath)
    content := string(body)

    if true == strings.Contains(content, "quiet-job.log") {
        t.Fatalf("expected no log redirection when LogDisabled=true, got:\n%s", content)
    }

    if true == strings.Contains(content, " >> '") {
        t.Fatalf("expected no `>>` redirect when LogDisabled=true, got:\n%s", content)
    }

    expectedLine := "0 4 * * * deploy /usr/local/bin/fakeapp quiet:job"
    if false == strings.Contains(content, expectedLine) {
        t.Fatalf("expected line without log redirection %q in:\n%s", expectedLine, content)
    }
}

func TestRunExpandsMultipleInstancesIntoSeparateEntries(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("billing:run", &testSchedule{
            Minute:    "0",
            Hour:      "2",
            Instances: 4,
        }),
    }

    _, err := runGenerateCommand(
        t,
        commands,
        []string{
            "--out", outputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
        },
    )
    if nil != err {
        t.Fatalf("Run returned unexpected error: %v", err)
    }

    body, _ := os.ReadFile(outputPath)
    content := string(body)

    for index := 1; index <= 4; index++ {
        expectedLine := fmt.Sprintf("0 2 * * * deploy /usr/local/bin/fakeapp billing:run --max-instances=4 --instance-index=%d >> '"+filepath.Join(tempDir, "logs", "billing-run-%d.log")+"' 2>&1", index, index)
        if false == strings.Contains(content, expectedLine) {
            t.Fatalf("expected instance %d line %q in:\n%s", index, expectedLine, content)
        }
    }
}

func TestRunSingleInstanceOmitsMaxInstancesFlag(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("billing:run", &testSchedule{
            Minute:    "0",
            Hour:      "2",
            Instances: 1,
        }),
    }

    _, err := runGenerateCommand(
        t,
        commands,
        []string{
            "--out", outputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
        },
    )
    if nil != err {
        t.Fatalf("Run returned unexpected error: %v", err)
    }

    body, _ := os.ReadFile(outputPath)
    content := string(body)

    if true == strings.Contains(content, "--max-instances") {
        t.Fatalf("expected no --max-instances flag when Instances=1, got:\n%s", content)
    }

    expectedLine := "0 2 * * * deploy /usr/local/bin/fakeapp billing:run >> '" + filepath.Join(tempDir, "logs", "billing-run.log") + "' 2>&1"
    if false == strings.Contains(content, expectedLine) {
        t.Fatalf("expected single line %q in:\n%s", expectedLine, content)
    }
}

func TestRunMultiInstancePreservesCustomCommandPartsAcrossInstances(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("wrapped:job", &testSchedule{
            Minute:    "0",
            Hour:      "5",
            Instances: 2,
            Command:   []string{"/usr/bin/flock", "-n", "/var/run/wrapped.lock", "/opt/myapp", "wrapped:job"},
        }),
    }

    _, err := runGenerateCommand(
        t,
        commands,
        []string{
            "--out", outputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
        },
    )
    if nil != err {
        t.Fatalf("Run returned unexpected error: %v", err)
    }

    body, _ := os.ReadFile(outputPath)
    content := string(body)

    if 2 != strings.Count(content, "/usr/bin/flock -n /var/run/wrapped.lock /opt/myapp wrapped:job") {
        t.Fatalf("expected exactly 2 entries with custom command parts, got:\n%s", content)
    }

    if true == strings.Contains(content, "--max-instances") {
        t.Fatalf("custom Command override should NOT receive --max-instances flag injection; got:\n%s", content)
    }

    for index := 1; index <= 2; index++ {
        expectedLogPath := filepath.Join(tempDir, "logs", fmt.Sprintf("wrapped-job-%d.log", index))
        if false == strings.Contains(content, expectedLogPath) {
            t.Fatalf("expected per-instance log path %q in:\n%s", expectedLogPath, content)
        }
    }
}

func TestRunRawLogFileNameKeepsColonsInAutoName(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("hotel:channel-manager:sync-allotment", &testSchedule{
            Minute:         "0",
            Hour:           "2",
            LogFileNameRaw: true,
        }),
    }

    _, err := runGenerateCommand(
        t,
        commands,
        []string{
            "--out", outputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
        },
    )
    if nil != err {
        t.Fatalf("Run returned unexpected error: %v", err)
    }

    body, _ := os.ReadFile(outputPath)
    content := string(body)

    expectedLog := filepath.Join(tempDir, "logs", "hotel:channel-manager:sync-allotment.log")
    if false == strings.Contains(content, expectedLog) {
        t.Fatalf("expected raw (unsanitized) log filename %q in:\n%s", expectedLog, content)
    }
}

func TestRunSanitizedLogFileNameReplacesColons(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("hotel:channel-manager:sync-allotment", &testSchedule{
            Minute: "0",
            Hour:   "2",
        }),
    }

    _, err := runGenerateCommand(
        t,
        commands,
        []string{
            "--out", outputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
        },
    )
    if nil != err {
        t.Fatalf("Run returned unexpected error: %v", err)
    }

    body, _ := os.ReadFile(outputPath)
    content := string(body)

    expectedLog := filepath.Join(tempDir, "logs", "hotel-channel-manager-sync-allotment.log")
    if false == strings.Contains(content, expectedLog) {
        t.Fatalf("expected sanitized log filename %q in:\n%s", expectedLog, content)
    }
}

func TestRunRejectsLogFileNameEscapingLogsDirectory(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("escaping:log", &testSchedule{
            Minute:      "0",
            LogFileName: "../escape.log",
        }),
    }

    _, err := runGenerateCommand(
        t,
        commands,
        []string{
            "--out", outputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
        },
    )
    if nil == err {
        t.Fatalf("expected error when Schedule.LogFileName escapes logs directory")
    }

    if false == strings.Contains(err.Error(), "escapes") {
        t.Fatalf("expected error to mention path escape, got: %v", err)
    }
}

func TestRunInstancesWithLogDisabledEmitsNoLogPaths(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("quiet:multi", &testSchedule{
            Minute:      "0",
            Hour:        "2",
            Instances:   3,
            LogDisabled: true,
        }),
    }

    _, err := runGenerateCommand(
        t,
        commands,
        []string{
            "--out", outputPath,
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
        },
    )
    if nil != err {
        t.Fatalf("Run returned unexpected error: %v", err)
    }

    body, _ := os.ReadFile(outputPath)
    content := string(body)

    if true == strings.Contains(content, " >> ") {
        t.Fatalf("expected no log redirection for any instance when LogDisabled=true, got:\n%s", content)
    }

    for index := 1; index <= 3; index++ {
        expectedLine := fmt.Sprintf("0 2 * * * deploy /usr/local/bin/fakeapp quiet:multi --max-instances=3 --instance-index=%d", index)
        if false == strings.Contains(content, expectedLine) {
            t.Fatalf("expected instance %d line %q in:\n%s", index, expectedLine, content)
        }
    }
}

func TestRunInstancesPreservesCompositeLogExtension(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("backup:run", &testSchedule{
            Minute:      "0",
            Hour:        "2",
            Instances:   2,
            LogFileName: "archive.tar.gz",
        }),
    }

    _, err := runGenerateCommand(
        t,
        commands,
        []string{
            "--out", outputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
        },
    )
    if nil != err {
        t.Fatalf("Run returned unexpected error: %v", err)
    }

    body, _ := os.ReadFile(outputPath)
    content := string(body)

    for index := 1; index <= 2; index++ {
        expectedLog := filepath.Join(tempDir, "logs", fmt.Sprintf("archive-%d.tar.gz", index))
        if false == strings.Contains(content, expectedLog) {
            t.Fatalf("expected composite-extension log %q in:\n%s", expectedLog, content)
        }
    }
}

func TestRunInstancesPreservesRawLogFileName(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("hotel:channel-manager:sync", &testSchedule{
            Minute:         "0",
            Hour:           "2",
            Instances:      2,
            LogFileNameRaw: true,
        }),
    }

    _, err := runGenerateCommand(
        t,
        commands,
        []string{
            "--out", outputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
        },
    )
    if nil != err {
        t.Fatalf("Run returned unexpected error: %v", err)
    }

    body, _ := os.ReadFile(outputPath)
    content := string(body)

    for index := 1; index <= 2; index++ {
        expectedLog := filepath.Join(tempDir, "logs", fmt.Sprintf("hotel:channel-manager:sync-%d.log", index))
        if false == strings.Contains(content, expectedLog) {
            t.Fatalf("expected raw multi-instance log %q in:\n%s", expectedLog, content)
        }
    }
}

func TestRunInstancesZeroIsNormalizedToOne(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("backup:run", &testSchedule{
            Minute:    "0",
            Hour:      "2",
            Instances: 0,
        }),
    }

    _, err := runGenerateCommand(
        t,
        commands,
        []string{
            "--out", outputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
        },
    )
    if nil != err {
        t.Fatalf("Run returned unexpected error: %v", err)
    }

    body, _ := os.ReadFile(outputPath)
    content := string(body)

    if true == strings.Contains(content, "--max-instances") {
        t.Fatalf("Instances=0 must be normalized to 1 (no --max-instances flag), got:\n%s", content)
    }

    expectedLine := "0 2 * * * deploy /usr/local/bin/fakeapp backup:run >> '" + filepath.Join(tempDir, "logs", "backup-run.log") + "' 2>&1"
    if false == strings.Contains(content, expectedLine) {
        t.Fatalf("expected single normalized entry %q in:\n%s", expectedLine, content)
    }
}

func TestRunInstancesNegativeIsRefusedNamingTheField(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("backup:run", &testSchedule{
            Minute:    "0",
            Hour:      "2",
            Instances: -3,
        }),
    }

    _, err := runGenerateCommand(
        t,
        commands,
        []string{
            "--out", outputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
        },
    )
    if nil == err {
        t.Fatal("expected a negative Instances to be refused")
    }

    var refusal *exception.Error
    if false == errors.As(err, &refusal) {
        t.Fatalf("expected an exception error, got %T: %v", err, err)
    }

    if "EntryConfig.Instances" != refusal.Context()["field"] || "backup:run" != refusal.Context()["commandName"] {
        t.Fatalf("expected the refusal to name the field and the command, got %v", refusal.Context())
    }

    if _, statErr := os.Stat(outputPath); nil == statErr {
        t.Fatal("expected no crontab written for a refused entry")
    }
}

func TestRunCreatesTheLogSubdirectoryTheLogFileNameNames(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")
    logsDirectory := filepath.Join(tempDir, "logs")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("nightly:report", &testSchedule{
            Minute:      "0",
            LogFileName: "nightly/report.log",
        }),
    }

    _, err := runGenerateCommand(
        t,
        commands,
        []string{
            "--out", outputPath,
            "--logs-directory", logsDirectory,
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
        },
    )
    if nil != err {
        t.Fatalf("expected the subdirectory log file name to generate, got: %v", err)
    }

    subdirectoryInfo, statErr := os.Stat(filepath.Join(logsDirectory, "nightly"))
    if nil != statErr {
        t.Fatalf("expected the log subdirectory to exist after generation: %v", statErr)
    }

    if false == subdirectoryInfo.IsDir() {
        t.Fatal("expected the created log path to be a directory")
    }
}

func TestGenerateCommand_EntryArgumentsReachTheGeneratedLine(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")

    commands := []clicontract.Command{
        newFakeCommandWithConfig("product:list", EntryConfig{
            Schedule:  &Schedule{Minute: "0", Hour: "3"},
            Arguments: []string{"--format=json", "--quiet"},
        }),
    }

    stdout, runErr := runGenerateCommand(
        t,
        commands,
        []string{
            "--out", outputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
        },
    )
    if nil != runErr {
        t.Fatalf("Run returned unexpected error: %v\nstdout=%s", runErr, stdout)
    }

    body, readErr := os.ReadFile(outputPath)
    if nil != readErr {
        t.Fatalf("failed to read crontab output %s: %v", outputPath, readErr)
    }

    expectedLine := "0 3 * * * deploy /usr/local/bin/fakeapp product:list --format=json --quiet >> '" + filepath.Join(tempDir, "logs", "product-list.log") + "' 2>&1"
    if false == strings.Contains(string(body), expectedLine) {
        t.Fatalf("expected the entry arguments on the generated line %q in:\n%s", expectedLine, string(body))
    }
}

func TestExpandEntriesForCommand_EveryEntryCarriesItsOwnSchedule(t *testing.T) {
    schedule := &Schedule{Minute: "0", Hour: "3"}

    entries, expandErr := expandEntriesForCommand(
        "reports:daily",
        &EntryConfig{Schedule: schedule, Instances: bound.Of(2)},
        "/usr/local/bin/fakeapp",
        "deploy",
        t.TempDir(),
        true,
        &logDirectoryOwnership{},
        DefaultGeneratorDirectoryMode,
    )
    if nil != expandErr {
        t.Fatalf("unexpected expand error: %v", expandErr)
    }

    if 2 != len(entries) {
        t.Fatalf("expected two entries, got %d", len(entries))
    }

    if entries[0].Schedule == schedule || entries[1].Schedule == schedule {
        t.Fatal("expected the entries to carry copies rather than the configured schedule itself")
    }

    if entries[0].Schedule == entries[1].Schedule {
        t.Fatal("expected the two instances to carry distinct schedules")
    }

    entries[0].Schedule.Defaults()

    if "3" != schedule.Hour || "" != schedule.DayOfMonth {
        t.Fatalf("expected the configured schedule untouched by a template calling Defaults, got %#v", schedule)
    }

    if "3" != entries[1].Schedule.Hour || "" != entries[1].Schedule.DayOfMonth {
        t.Fatalf("expected the sibling entry untouched, got %#v", entries[1].Schedule)
    }
}

func TestResolveEntryLogPath_AMultiInstanceNameInADottedSubdirectoryKeepsTheDirectory(t *testing.T) {
    logsDirectory := t.TempDir()

    resolved, _, resolveErr := resolveEntryLogPath("reports:daily", &EntryConfig{LogFileName: "cron.d/app.log"}, logsDirectory, 2, 1, true, "", DefaultGeneratorDirectoryMode)
    if nil != resolveErr {
        t.Fatalf("resolve: %v", resolveErr)
    }

    if filepath.Join(logsDirectory, "cron.d", "app-1.log") != resolved {
        t.Fatalf("expected the instance suffix on the file's own name, got %q", resolved)
    }
}

func TestRunRefusesAShellScriptCommandFollowedByArguments(t *testing.T) {
    for name, command := range map[string][]string{
        "sh -c":         {"sh", "-c", "/usr/local/bin/fakeapp reports:daily"},
        "/bin/bash -ec": {"/bin/bash", "-ec", "/usr/local/bin/fakeapp reports:daily"},
    } {
        tempDir := t.TempDir()
        outputPath := filepath.Join(tempDir, "crontab")

        _, runErr := runGenerateCommand(
            t,
            []clicontract.Command{
                newFakeCommandWithConfig("reports:daily", EntryConfig{
                    Schedule:  &Schedule{Minute: "0", Hour: "3"},
                    Command:   command,
                    Arguments: []string{"--format=json"},
                }),
            },
            []string{
                "--out", outputPath,
                "--logs-directory", filepath.Join(tempDir, "logs"),
                "--binary", "/usr/local/bin/fakeapp",
                "--user", "deploy",
            },
        )
        if false == errors.Is(runErr, ErrShellScriptArguments) {
            t.Fatalf("%s: expected ErrShellScriptArguments, got %v", name, runErr)
        }

        if "reports:daily" != exception.LogContext(runErr, exception.LogContextOptions{})["commandName"] {
            t.Fatalf("%s: expected the refusal to name the entry's command, got %v", name, exception.LogContext(runErr, exception.LogContextOptions{}))
        }

        if _, statErr := os.Stat(outputPath); false == errors.Is(statErr, os.ErrNotExist) {
            t.Fatalf("%s: expected no manifest written, got %v", name, statErr)
        }
    }
}

func TestRunAdmitsAShellScriptCommandWithoutArguments(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")

    _, runErr := runGenerateCommand(
        t,
        []clicontract.Command{
            newFakeCommandWithConfig("reports:daily", EntryConfig{
                Schedule: &Schedule{Minute: "0", Hour: "3"},
                Command:  []string{"sh", "-c", "/usr/local/bin/fakeapp reports:daily --format=json"},
            }),
        },
        []string{
            "--out", outputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
        },
    )
    if nil != runErr {
        t.Fatalf("generate: %v", runErr)
    }

    content, readErr := os.ReadFile(outputPath)
    if nil != readErr {
        t.Fatalf("read: %v", readErr)
    }

    if false == strings.Contains(string(content), "sh -c '/usr/local/bin/fakeapp reports:daily --format=json'") {
        t.Fatalf("expected the shell script line, got: %s", content)
    }
}

func TestRunAppendsTheArgumentsAfterACommandRunningNoShellScript(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")

    _, runErr := runGenerateCommand(
        t,
        []clicontract.Command{
            newFakeCommandWithConfig("reports:daily", EntryConfig{
                Schedule:  &Schedule{Minute: "0", Hour: "3"},
                Command:   []string{"nice", "-n", "10", "/usr/local/bin/fakeapp", "reports:daily"},
                Arguments: []string{"--format=json"},
            }),
        },
        []string{
            "--out", outputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
        },
    )
    if nil != runErr {
        t.Fatalf("generate: %v", runErr)
    }

    content, readErr := os.ReadFile(outputPath)
    if nil != readErr {
        t.Fatalf("read: %v", readErr)
    }

    if false == strings.Contains(string(content), "nice -n 10 /usr/local/bin/fakeapp reports:daily --format=json") {
        t.Fatalf("expected the entry's arguments after its command, got: %s", content)
    }
}

func TestRunAnEntryCommandIsFollowedByTheEntrysArguments(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")

    _, runErr := runGenerateCommand(
        t,
        []clicontract.Command{
            newFakeCommandWithConfig("reports:daily", EntryConfig{
                Schedule:  &Schedule{Minute: "0", Hour: "3"},
                Command:   []string{"/usr/bin/php", "bin/console", "reports:daily"},
                Arguments: []string{"--format=json"},
            }),
        },
        []string{
            "--out", outputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
        },
    )
    if nil != runErr {
        t.Fatalf("generate: %v", runErr)
    }

    content, readErr := os.ReadFile(outputPath)
    if nil != readErr {
        t.Fatalf("read: %v", readErr)
    }

    if false == strings.Contains(string(content), "reports:daily --format=json") {
        t.Fatalf("expected the entry's arguments after its command, got: %s", content)
    }
}

func TestEntryLogPath_ANameResolvingToTheLogsDirectoryItselfIsRefused(t *testing.T) {
    logsDirectory := t.TempDir()

    for _, logFileName := range []string{".", "sub/.."} {
        if _, pathErr := entryLogPath("reports:daily", &EntryConfig{LogFileName: logFileName}, logsDirectory, 1, 1, true); false == errors.Is(pathErr, ErrDestinationEscape) {
            t.Fatalf("%q: expected the logs directory refused as a log file, got %v", logFileName, pathErr)
        }
    }
}

func resolveEntryLogPath(
    commandName string,
    config *EntryConfig,
    logsDirectory string,
    instances int,
    index int,
    requiresLogPath bool,
    logDirectoryOwner string,
    directoryMode os.FileMode,
) (logPath string, unownedDirectory string, err error) {
    logPath, unownedDirectory, _, err = resolveEntryLogPathHandingOver(commandName, config, logsDirectory, instances, index, requiresLogPath, logDirectoryOwner, directoryMode)

    return logPath, unownedDirectory, err
}
