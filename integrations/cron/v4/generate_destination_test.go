package cron

import (
    "errors"
    "fmt"
    "os"
    "path/filepath"
    "strings"
    "testing"

    "github.com/precision-soft/melody/v4/atomicfile"
    clicontract "github.com/precision-soft/melody/v4/cli/contract"
)

func TestRunGroupsEntriesByDestinationFile(t *testing.T) {
    tempDir := t.TempDir()
    defaultOutputPath := filepath.Join(tempDir, "crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("default:job", &testSchedule{Minute: "0", Hour: "1"}),
        newFakeCommandWithSchedule("billing:job", &testSchedule{
            Minute:          "0",
            Hour:            "2",
            DestinationFile: "billing-crontab",
        }),
        newFakeCommandWithSchedule("absolute:job", &testSchedule{
            Minute:          "30",
            DestinationFile: filepath.Join(tempDir, "abs-crontab"),
        }),
    }

    _, err := runGenerateCommand(
        t,
        commands,
        []string{
            "--out", defaultOutputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
        },
    )
    if nil != err {
        t.Fatalf("Run returned unexpected error: %v", err)
    }

    defaultBody, defaultErr := os.ReadFile(defaultOutputPath)
    if nil != defaultErr {
        t.Fatalf("expected default crontab at %s, got: %v", defaultOutputPath, defaultErr)
    }
    if false == strings.Contains(string(defaultBody), "default:job") {
        t.Fatalf("expected default crontab to contain default:job entry, got:\n%s", string(defaultBody))
    }
    if true == strings.Contains(string(defaultBody), "billing:job") {
        t.Fatalf("default crontab must not contain billing:job entry, got:\n%s", string(defaultBody))
    }

    billingPath := filepath.Join(tempDir, "billing-crontab")
    billingBody, billingErr := os.ReadFile(billingPath)
    if nil != billingErr {
        t.Fatalf("expected billing crontab at %s, got: %v", billingPath, billingErr)
    }
    if false == strings.Contains(string(billingBody), "billing:job") {
        t.Fatalf("expected billing crontab to contain billing:job entry, got:\n%s", string(billingBody))
    }

    absolutePath := filepath.Join(tempDir, "abs-crontab")
    absoluteBody, absoluteErr := os.ReadFile(absolutePath)
    if nil != absoluteErr {
        t.Fatalf("expected absolute-destination crontab at %s, got: %v", absolutePath, absoluteErr)
    }
    if false == strings.Contains(string(absoluteBody), "absolute:job") {
        t.Fatalf("expected absolute crontab to contain absolute:job entry, got:\n%s", string(absoluteBody))
    }
}

func TestRunWritesHeartbeatToEveryDestinationFile(t *testing.T) {
    tempDir := t.TempDir()
    defaultOutputPath := filepath.Join(tempDir, "crontab")
    heartbeatPath := filepath.Join(tempDir, "heartbeat.crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("default:job", &testSchedule{Minute: "0", Hour: "1"}),
        newFakeCommandWithSchedule("billing:job", &testSchedule{
            Minute:          "0",
            Hour:            "2",
            DestinationFile: "billing-crontab",
        }),
    }

    _, err := runGenerateCommand(
        t,
        commands,
        []string{
            "--out", defaultOutputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
            "--heartbeat-path", heartbeatPath,
        },
    )
    if nil != err {
        t.Fatalf("Run returned unexpected error: %v", err)
    }

    expectedHeartbeat := "* * * * * deploy /bin/touch " + heartbeatPath

    defaultBody, _ := os.ReadFile(defaultOutputPath)
    if false == strings.Contains(string(defaultBody), expectedHeartbeat) {
        t.Fatalf("expected heartbeat in default crontab, got:\n%s", string(defaultBody))
    }

    billingBody, _ := os.ReadFile(filepath.Join(tempDir, "billing-crontab"))
    if false == strings.Contains(string(billingBody), expectedHeartbeat) {
        t.Fatalf("expected heartbeat in billing crontab, got:\n%s", string(billingBody))
    }
}

func TestRunGroupsMultipleEntriesIntoSameDestinationFile(t *testing.T) {
    tempDir := t.TempDir()
    defaultOutputPath := filepath.Join(tempDir, "crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("billing:run", &testSchedule{
            Minute:          "0",
            Hour:            "2",
            DestinationFile: "billing-crontab",
        }),
        newFakeCommandWithSchedule("billing:reconcile", &testSchedule{
            Minute:          "30",
            Hour:            "2",
            DestinationFile: "billing-crontab",
        }),
    }

    _, err := runGenerateCommand(
        t,
        commands,
        []string{
            "--out", defaultOutputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
        },
    )
    if nil != err {
        t.Fatalf("Run returned unexpected error: %v", err)
    }

    billingPath := filepath.Join(tempDir, "billing-crontab")
    body, readErr := os.ReadFile(billingPath)
    if nil != readErr {
        t.Fatalf("expected billing crontab at %s, got: %v", billingPath, readErr)
    }
    content := string(body)

    runIndex := strings.Index(content, "billing:run")
    reconcileIndex := strings.Index(content, "billing:reconcile")
    if -1 == runIndex || -1 == reconcileIndex {
        t.Fatalf("expected both billing entries in same file; run=%d reconcile=%d in:\n%s", runIndex, reconcileIndex, content)
    }

    if false == (runIndex < reconcileIndex) {
        t.Fatalf("expected registration order billing:run < billing:reconcile; got positions %d %d", runIndex, reconcileIndex)
    }

    if _, statErr := os.Stat(defaultOutputPath); false == os.IsNotExist(statErr) {
        t.Fatalf("expected no default-destination file when all entries route elsewhere; statErr=%v", statErr)
    }
}

func TestRunHeartbeatOnlyInCustomDestinationsWhenNoDefaultBucket(t *testing.T) {
    tempDir := t.TempDir()
    defaultOutputPath := filepath.Join(tempDir, "crontab")
    heartbeatPath := filepath.Join(tempDir, "heartbeat.crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("billing:job", &testSchedule{
            Minute:          "0",
            Hour:            "2",
            DestinationFile: "billing-crontab",
        }),
    }

    _, err := runGenerateCommand(
        t,
        commands,
        []string{
            "--out", defaultOutputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
            "--heartbeat-path", heartbeatPath,
        },
    )
    if nil != err {
        t.Fatalf("Run returned unexpected error: %v", err)
    }

    expectedHeartbeat := "* * * * * deploy /bin/touch " + heartbeatPath

    billingBody, billingErr := os.ReadFile(filepath.Join(tempDir, "billing-crontab"))
    if nil != billingErr {
        t.Fatalf("expected billing crontab to be written, got: %v", billingErr)
    }
    if false == strings.Contains(string(billingBody), expectedHeartbeat) {
        t.Fatalf("expected heartbeat in billing crontab, got:\n%s", string(billingBody))
    }

    if _, statErr := os.Stat(defaultOutputPath); false == os.IsNotExist(statErr) {
        t.Fatalf("expected default-destination file to NOT exist when no default-bucket entries; statErr=%v", statErr)
    }
}

func TestRunHeartbeatDestinationDefaultRestrictsToDefault(t *testing.T) {
    tempDir := t.TempDir()
    defaultOutputPath := filepath.Join(tempDir, "crontab")
    heartbeatPath := filepath.Join(tempDir, "heartbeat.crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("default:job", &testSchedule{Minute: "0", Hour: "1"}),
        newFakeCommandWithSchedule("billing:job", &testSchedule{
            Minute:          "0",
            Hour:            "2",
            DestinationFile: "billing-crontab",
        }),
    }

    _, err := runGenerateCommand(
        t,
        commands,
        []string{
            "--out", defaultOutputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
            "--heartbeat-path", heartbeatPath,
            "--heartbeat-destination", "default",
        },
    )
    if nil != err {
        t.Fatalf("Run returned unexpected error: %v", err)
    }

    expectedHeartbeat := "* * * * * deploy /bin/touch " + heartbeatPath

    defaultBody, _ := os.ReadFile(defaultOutputPath)
    if false == strings.Contains(string(defaultBody), expectedHeartbeat) {
        t.Fatalf("expected heartbeat in default crontab, got:\n%s", string(defaultBody))
    }

    billingBody, _ := os.ReadFile(filepath.Join(tempDir, "billing-crontab"))
    if true == strings.Contains(string(billingBody), expectedHeartbeat) {
        t.Fatalf("did not expect heartbeat in billing crontab when --heartbeat-destination=default, got:\n%s", string(billingBody))
    }
}

func TestRunHeartbeatDestinationRelativePath(t *testing.T) {
    tempDir := t.TempDir()
    defaultOutputPath := filepath.Join(tempDir, "crontab")
    heartbeatPath := filepath.Join(tempDir, "heartbeat.crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("default:job", &testSchedule{Minute: "0", Hour: "1"}),
        newFakeCommandWithSchedule("billing:job", &testSchedule{
            Minute:          "0",
            Hour:            "2",
            DestinationFile: "billing-crontab",
        }),
    }

    _, err := runGenerateCommand(
        t,
        commands,
        []string{
            "--out", defaultOutputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
            "--heartbeat-path", heartbeatPath,
            "--heartbeat-destination", "billing-crontab",
        },
    )
    if nil != err {
        t.Fatalf("Run returned unexpected error: %v", err)
    }

    expectedHeartbeat := "* * * * * deploy /bin/touch " + heartbeatPath

    defaultBody, _ := os.ReadFile(defaultOutputPath)
    if true == strings.Contains(string(defaultBody), expectedHeartbeat) {
        t.Fatalf("did not expect heartbeat in default crontab, got:\n%s", string(defaultBody))
    }

    billingBody, _ := os.ReadFile(filepath.Join(tempDir, "billing-crontab"))
    if false == strings.Contains(string(billingBody), expectedHeartbeat) {
        t.Fatalf("expected heartbeat in billing crontab, got:\n%s", string(billingBody))
    }
}

func TestRunHeartbeatDestinationErrorsOnUnmatched(t *testing.T) {
    tempDir := t.TempDir()
    defaultOutputPath := filepath.Join(tempDir, "crontab")
    heartbeatPath := filepath.Join(tempDir, "heartbeat.crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("default:job", &testSchedule{Minute: "0", Hour: "1"}),
    }

    _, err := runGenerateCommand(
        t,
        commands,
        []string{
            "--out", defaultOutputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
            "--heartbeat-path", heartbeatPath,
            "--heartbeat-destination", "missing-crontab",
        },
    )
    if nil == err {
        t.Fatalf("expected error for unmatched --heartbeat-destination value")
    }

    if false == strings.Contains(err.Error(), "missing-crontab") {
        t.Fatalf("expected error to mention the offending value, got: %v", err)
    }
}

func TestRunRejectsDestinationFileEscapingDefaultDir(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("escaping:job", &testSchedule{
            Minute:          "0",
            DestinationFile: "../escape-crontab",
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
        t.Fatalf("expected error when relative DestinationFile escapes the default dir")
    }

    if false == strings.Contains(err.Error(), "escapes") {
        t.Fatalf("expected error to mention path escape, got: %v", err)
    }
}

func TestRunAtomicWriteLeavesNoTempFileOnSuccess(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("backup:run", &testSchedule{Minute: "0", Hour: "2"}),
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

    entries, readErr := os.ReadDir(tempDir)
    if nil != readErr {
        t.Fatalf("could not read temp dir: %v", readErr)
    }

    for _, entry := range entries {
        if true == strings.HasSuffix(entry.Name(), ".tmp") {
            t.Fatalf("expected no leftover .tmp file after successful write; found %q", entry.Name())
        }
    }

    if _, statErr := os.Stat(outputPath); nil != statErr {
        t.Fatalf("expected destination file at %s, got: %v", outputPath, statErr)
    }
}

func TestRunAtomicWriteHandlesConcurrentRuns(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")
    logsDirectory := filepath.Join(tempDir, "logs")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("backup:run", &testSchedule{Minute: "0", Hour: "2"}),
    }

    const runs = 5
    errCh := make(chan error, runs)

    for runIndex := 0; runIndex < runs; runIndex++ {
        go func() {
            _, runErr := runGenerateCommand(
                t,
                commands,
                []string{
                    "--out", outputPath,
                    "--logs-directory", logsDirectory,
                    "--binary", "/usr/local/bin/fakeapp",
                    "--user", "deploy",
                },
            )
            errCh <- runErr
        }()
    }

    for runIndex := 0; runIndex < runs; runIndex++ {
        if runErr := <-errCh; nil != runErr {
            t.Fatalf("concurrent Run returned unexpected error: %v", runErr)
        }
    }

    if _, statErr := os.Stat(outputPath); nil != statErr {
        t.Fatalf("expected destination file at %s after concurrent runs, got: %v", outputPath, statErr)
    }

    entries, readErr := os.ReadDir(tempDir)
    if nil != readErr {
        t.Fatalf("could not read temp dir: %v", readErr)
    }

    for _, entry := range entries {
        if true == strings.HasSuffix(entry.Name(), ".tmp") {
            t.Fatalf("expected no leftover .tmp file after concurrent runs; found %q", entry.Name())
        }
    }

    finalContent, readContentErr := os.ReadFile(outputPath)
    if nil != readContentErr {
        t.Fatalf("could not read destination file: %v", readContentErr)
    }
    if false == strings.Contains(string(finalContent), "backup:run") {
        t.Fatalf("expected destination to contain backup:run entry, got:\n%s", finalContent)
    }
}

func TestRunHeartbeatDestinationAbsolutePath(t *testing.T) {
    tempDir := t.TempDir()
    defaultOutputPath := filepath.Join(tempDir, "crontab")
    heartbeatPath := filepath.Join(tempDir, "heartbeat.crontab")
    absoluteDestination := filepath.Join(tempDir, "absolute-crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("default:job", &testSchedule{Minute: "0", Hour: "1"}),
        newFakeCommandWithSchedule("absolute:job", &testSchedule{
            Minute:          "30",
            DestinationFile: absoluteDestination,
        }),
    }

    _, err := runGenerateCommand(
        t,
        commands,
        []string{
            "--out", defaultOutputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
            "--heartbeat-path", heartbeatPath,
            "--heartbeat-destination", absoluteDestination,
        },
    )
    if nil != err {
        t.Fatalf("Run returned unexpected error: %v", err)
    }

    expectedHeartbeat := "* * * * * deploy /bin/touch " + heartbeatPath

    absoluteBody, absoluteErr := os.ReadFile(absoluteDestination)
    if nil != absoluteErr {
        t.Fatalf("expected absolute destination at %s, got: %v", absoluteDestination, absoluteErr)
    }
    if false == strings.Contains(string(absoluteBody), expectedHeartbeat) {
        t.Fatalf("expected heartbeat in absolute destination, got:\n%s", string(absoluteBody))
    }

    defaultBody, _ := os.ReadFile(defaultOutputPath)
    if true == strings.Contains(string(defaultBody), expectedHeartbeat) {
        t.Fatalf("did not expect heartbeat in default crontab when --heartbeat-destination is an absolute path; got:\n%s", string(defaultBody))
    }
}

func TestAtomicWriteFileRollsBackTemporaryOnRenameFailure(t *testing.T) {
    tempDir := t.TempDir()
    destination := filepath.Join(tempDir, "blocking")

    if mkdirErr := os.Mkdir(destination, 0o755); nil != mkdirErr {
        t.Fatalf("setup: could not create blocking directory: %v", mkdirErr)
    }

    writeErr := atomicWriteFile(destination, []byte("payload"), 0o644)
    if nil == writeErr {
        t.Fatalf("expected atomicWriteFile to fail when destination is an existing directory; got nil")
    }

    entries, readErr := os.ReadDir(tempDir)
    if nil != readErr {
        t.Fatalf("could not read temp dir: %v", readErr)
    }

    for _, entry := range entries {
        if "blocking" == entry.Name() {
            continue
        }
        t.Fatalf("expected no temporary residue after rollback; found %q", entry.Name())
    }
}

func TestAtomicWriteFileKeepsTheModeOfAnExistingDestination(t *testing.T) {
    tempDir := t.TempDir()

    narrowed := filepath.Join(tempDir, "narrowed")
    if writeErr := os.WriteFile(narrowed, []byte("before"), 0o600); nil != writeErr {
        t.Fatalf("setup: %v", writeErr)
    }
    if chmodErr := os.Chmod(narrowed, 0o600); nil != chmodErr {
        t.Fatalf("setup: %v", chmodErr)
    }

    if writeErr := atomicWriteFile(narrowed, []byte("after"), 0o644); nil != writeErr {
        t.Fatalf("atomicWriteFile: %v", writeErr)
    }

    info, statErr := os.Stat(narrowed)
    if nil != statErr {
        t.Fatalf("stat: %v", statErr)
    }
    if os.FileMode(0o600) != info.Mode().Perm() {
        t.Fatalf("expected the narrowed destination to keep 0600 across the rewrite, got %#o", info.Mode().Perm())
    }

    content, readErr := os.ReadFile(narrowed)
    if nil != readErr || "after" != string(content) {
        t.Fatalf("expected the content rewritten, got %q (%v)", content, readErr)
    }

    fresh := filepath.Join(tempDir, "fresh")
    if writeErr := atomicWriteFile(fresh, []byte("new"), 0o644); nil != writeErr {
        t.Fatalf("atomicWriteFile: %v", writeErr)
    }

    info, statErr = os.Stat(fresh)
    if nil != statErr {
        t.Fatalf("stat: %v", statErr)
    }
    if os.FileMode(0o644) != info.Mode().Perm() {
        t.Fatalf("expected a fresh destination created with the caller's mode, got %#o", info.Mode().Perm())
    }
}

func TestAtomicWriteFileReplacesADestinationWhoseBasenameFillsTheFilesystemComponent(t *testing.T) {
    tempDir := t.TempDir()
    destination := filepath.Join(tempDir, strings.Repeat("c", 255))

    if writeErr := os.WriteFile(destination, []byte("first"), 0o644); nil != writeErr {
        t.Fatalf("setup: %v", writeErr)
    }

    if writeErr := atomicWriteFile(destination, []byte("second"), 0o644); nil != writeErr {
        t.Fatalf("expected a destination of 255 bytes to be replaced, got %v", writeErr)
    }

    written, readErr := os.ReadFile(destination)
    if nil != readErr || "second" != string(written) {
        t.Fatalf("expected the replaced content, got %q, %v", string(written), readErr)
    }

    entries, readDirErr := os.ReadDir(tempDir)
    if nil != readDirErr || 1 != len(entries) {
        t.Fatalf("expected only the destination in the directory, got %v, %v", entries, readDirErr)
    }
}

func TestRunADirectoryFsyncFailureAfterTheRenameStillReportsTheWrittenDestination(t *testing.T) {
    previous := atomicWrite
    t.Cleanup(func() { atomicWrite = previous })

    atomicWrite = func(path string, payload []byte, config atomicfile.WriteConfig) error {
        if writeErr := previous(path, payload, config); nil != writeErr {
            return writeErr
        }

        return fmt.Errorf("%w: %w", atomicfile.ErrDirectorySync, errors.New("fsync refused"))
    }

    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")

    stdout, runErr := runGenerateCommand(
        t,
        []clicontract.Command{newFakeCommandWithConfig("reports:daily", EntryConfig{Schedule: &Schedule{Minute: "0", Hour: "3"}})},
        []string{
            "--out", outputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
        },
    )
    if false == errors.Is(runErr, atomicfile.ErrDirectorySync) {
        t.Fatalf("expected the fsync failure answered, got %v", runErr)
    }

    if false == strings.Contains(stdout, "wrote 1 entries to "+outputPath) {
        t.Fatalf("expected the report to name the destination the rename left on disk, got %q", stdout)
    }
}

func TestRunAHeartbeatOnTheDefaultDestinationIsRefusedWhenNoEntryWritesIt(t *testing.T) {
    tempDir := t.TempDir()

    _, runErr := runGenerateCommand(
        t,
        []clicontract.Command{
            newFakeCommandWithConfig("reports:daily", EntryConfig{Schedule: &Schedule{Minute: "0", Hour: "3"}, DestinationFile: "reports.crontab"}),
        },
        []string{
            "--out", filepath.Join(tempDir, "crontab"),
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
            "--heartbeat-path", filepath.Join(tempDir, "heartbeat"),
            "--heartbeat-destination", "default",
        },
    )
    if false == errors.Is(runErr, ErrHeartbeatDestinationDefaultMissing) {
        t.Fatalf("expected ErrHeartbeatDestinationDefaultMissing, got %v", runErr)
    }
}

func TestRunAnOutputPathUnderARegularFileIsRefused(t *testing.T) {
    tempDir := t.TempDir()
    blocker := filepath.Join(tempDir, "blocker")

    if writeErr := os.WriteFile(blocker, []byte("x"), 0o644); nil != writeErr {
        t.Fatalf("setup: %v", writeErr)
    }

    _, runErr := runGenerateCommand(
        t,
        []clicontract.Command{newFakeCommandWithConfig("reports:daily", EntryConfig{Schedule: &Schedule{Minute: "0", Hour: "3"}})},
        []string{
            "--out", filepath.Join(blocker, "crontab"),
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
        },
    )
    if nil == runErr {
        t.Fatal("expected an output path whose directory is a regular file refused")
    }
}
