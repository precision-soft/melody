package cron

import (
    "bytes"
    "context"
    "encoding/json"
    "errors"
    "os"
    "os/user"
    "path/filepath"
    "strings"
    "testing"
    "time"

    melodycli "github.com/precision-soft/melody/v4/cli"
    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/cli/output"
    melodyconfig "github.com/precision-soft/melody/v4/config"
    configcontract "github.com/precision-soft/melody/v4/config/contract"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

func TestNewGenerateCommand_Identity(t *testing.T) {
    command := newGenerateCommandForTest(nil)

    if "melody:cron:generate" != command.Name() {
        t.Fatalf("Name() = %q, want %q", command.Name(), "melody:cron:generate")
    }

    if "" == command.Description() {
        t.Fatalf("Description() should not be empty")
    }

    flags := command.Flags()
    expectedFlagCount := 12 + len(output.StandardFlags())
    if expectedFlagCount != len(flags) {
        t.Fatalf("expected %d flags (12 own + the standard set), got %d", expectedFlagCount, len(flags))
    }
}

func TestRunWritesFileWithEntriesForCommandsImplementingMetadata(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("product:list", &testSchedule{Minute: "0", Hour: "3"}),
        newFakeCommandWithSchedule("billing:cleanup", &testSchedule{Minute: "*/15"}),
        newFakePlainCommand("debug:router"),
    }

    stdout, err := runGenerateCommand(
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
        t.Fatalf("Run returned unexpected error: %v\nstdout=%s", err, stdout)
    }

    body, readErr := os.ReadFile(outputPath)
    if nil != readErr {
        t.Fatalf("failed to read crontab output %s: %v", outputPath, readErr)
    }

    content := string(body)

    expectedListLine := "0 3 * * * deploy /usr/local/bin/fakeapp product:list >> '" + filepath.Join(tempDir, "logs", "product-list.log") + "' 2>&1"
    if false == strings.Contains(content, expectedListLine) {
        t.Fatalf("expected product:list line %q in:\n%s", expectedListLine, content)
    }

    expectedCleanupLine := "*/15 * * * * deploy /usr/local/bin/fakeapp billing:cleanup >> '" + filepath.Join(tempDir, "logs", "billing-cleanup.log") + "' 2>&1"
    if false == strings.Contains(content, expectedCleanupLine) {
        t.Fatalf("expected billing:cleanup line %q in:\n%s", expectedCleanupLine, content)
    }

    if true == strings.Contains(content, "debug:router") {
        t.Fatalf("debug:router does not implement Metadata; must not appear in:\n%s", content)
    }
}

func TestRunSkipsCommandsWhoseCronScheduleReturnsNil(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("nil:schedule", nil),
        newFakeCommandWithSchedule("real:schedule", &testSchedule{Minute: "30"}),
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

    body, readErr := os.ReadFile(outputPath)
    if nil != readErr {
        t.Fatalf("failed to read crontab output: %v", readErr)
    }

    content := string(body)
    if true == strings.Contains(content, "nil:schedule") {
        t.Fatalf("commands with nil CronSchedule() must be skipped; got:\n%s", content)
    }

    if false == strings.Contains(content, "real:schedule") {
        t.Fatalf("real:schedule entry missing in:\n%s", content)
    }
}

func TestRunWritesHeartbeatOnlyFileWhenNoEntriesAndHeartbeatPathProvided(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")
    heartbeatPath := filepath.Join(tempDir, "heartbeat.crontab")

    commands := []clicontract.Command{
        newFakePlainCommand("debug:router"),
    }

    _, err := runGenerateCommand(
        t,
        commands,
        []string{
            "--out", outputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
            "--heartbeat-path", heartbeatPath,
        },
    )
    if nil != err {
        t.Fatalf("Run returned unexpected error: %v", err)
    }

    body, readErr := os.ReadFile(outputPath)
    if nil != readErr {
        t.Fatalf("failed to read crontab output: %v", readErr)
    }

    content := string(body)
    expectedHeartbeat := "* * * * * deploy /bin/touch " + heartbeatPath
    if false == strings.Contains(content, expectedHeartbeat) {
        t.Fatalf("expected heartbeat line %q in:\n%s", expectedHeartbeat, content)
    }
}

func TestRunDoesNotWriteFileWhenNoEntriesAndNoHeartbeat(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")

    commands := []clicontract.Command{
        newFakePlainCommand("debug:router"),
    }

    stdout, err := runGenerateCommand(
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

    if false == strings.Contains(stdout, "nothing to write") {
        t.Fatalf("expected stdout to contain 'nothing to write', got: %q", stdout)
    }

    if _, statErr := os.Stat(outputPath); false == os.IsNotExist(statErr) {
        t.Fatalf("expected no file at %s when no entries and no heartbeat; statErr=%v", outputPath, statErr)
    }
}

func TestRunHonorsPerCommandUserOverride(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("custom:user", &testSchedule{Minute: "0", User: "ec2-user"}),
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

    if false == strings.Contains(content, " ec2-user /usr/local/bin/fakeapp custom:user ") {
        t.Fatalf("expected per-command user 'ec2-user' to override --user default, got:\n%s", content)
    }
}

func TestRunPreservesRegistrationOrder(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("zeta:job", &testSchedule{Minute: "0"}),
        newFakeCommandWithSchedule("alpha:job", &testSchedule{Minute: "0"}),
        newFakeCommandWithSchedule("mike:job", &testSchedule{Minute: "0"}),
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

    zetaIndex := strings.Index(content, "zeta:job")
    alphaIndex := strings.Index(content, "alpha:job")
    mikeIndex := strings.Index(content, "mike:job")

    if -1 == zetaIndex || -1 == alphaIndex || -1 == mikeIndex {
        t.Fatalf("expected all three entries; zeta=%d alpha=%d mike=%d", zetaIndex, alphaIndex, mikeIndex)
    }

    if false == (zetaIndex < alphaIndex && alphaIndex < mikeIndex) {
        t.Fatalf("expected registration order zeta < alpha < mike; got positions %d %d %d", zetaIndex, alphaIndex, mikeIndex)
    }
}

func TestRunPreservesRegistrationOrderWithinSharedDestination(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "default.crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("zeta:job", &testSchedule{Minute: "0", DestinationFile: "shared.crontab"}),
        newFakeCommandWithSchedule("alpha:job", &testSchedule{Minute: "0", DestinationFile: "shared.crontab"}),
        newFakeCommandWithSchedule("mike:job", &testSchedule{Minute: "0", DestinationFile: "shared.crontab"}),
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

    body, readErr := os.ReadFile(filepath.Join(tempDir, "shared.crontab"))
    if nil != readErr {
        t.Fatalf("expected shared.crontab to exist: %v", readErr)
    }
    content := string(body)

    zetaIndex := strings.Index(content, "zeta:job")
    alphaIndex := strings.Index(content, "alpha:job")
    mikeIndex := strings.Index(content, "mike:job")

    if -1 == zetaIndex || -1 == alphaIndex || -1 == mikeIndex {
        t.Fatalf("expected all three entries in shared destination; zeta=%d alpha=%d mike=%d", zetaIndex, alphaIndex, mikeIndex)
    }

    if false == (zetaIndex < alphaIndex && alphaIndex < mikeIndex) {
        t.Fatalf("expected registration order zeta < alpha < mike in shared destination; got positions %d %d %d", zetaIndex, alphaIndex, mikeIndex)
    }
}

func TestRunUsesParameterDefaultsWhenFlagsNotProvided(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("backup:run", &testSchedule{Minute: "0", Hour: "2"}),
    }

    configuration := newStubConfiguration(map[string]string{
        ParameterUser:          "deploy",
        ParameterLogsDirectory: filepath.Join(tempDir, "param-logs"),
        ParameterBinary:        "/opt/melody/app",
    })

    _, err := runGenerateCommandWithConfiguration(
        t,
        commands,
        []string{"--out", outputPath},
        configuration,
    )
    if nil != err {
        t.Fatalf("Run returned unexpected error: %v", err)
    }

    body, _ := os.ReadFile(outputPath)
    content := string(body)

    expectedLine := "0 2 * * * deploy /opt/melody/app backup:run >> '" + filepath.Join(tempDir, "param-logs", "backup-run.log") + "' 2>&1"
    if false == strings.Contains(content, expectedLine) {
        t.Fatalf("expected line %q sourced from parameters in:\n%s", expectedLine, content)
    }
}

func TestRunCLIFlagOverridesParameterDefault(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("backup:run", &testSchedule{Minute: "0", Hour: "2"}),
    }

    configuration := newStubConfiguration(map[string]string{
        ParameterUser:   "deploy",
        ParameterBinary: "/opt/melody/app",
    })

    _, err := runGenerateCommandWithConfiguration(
        t,
        commands,
        []string{
            "--out", outputPath,
            "--logs-directory", filepath.Join(tempDir, "cli-logs"),
            "--binary", "/usr/local/bin/cli-override",
            "--user", "cli-user",
        },
        configuration,
    )
    if nil != err {
        t.Fatalf("Run returned unexpected error: %v", err)
    }

    body, _ := os.ReadFile(outputPath)
    content := string(body)

    expectedLine := "0 2 * * * cli-user /usr/local/bin/cli-override backup:run >> '" + filepath.Join(tempDir, "cli-logs", "backup-run.log") + "' 2>&1"
    if false == strings.Contains(content, expectedLine) {
        t.Fatalf("expected CLI flag values to override parameters in:\n%s", content)
    }
}

func TestRunErrorsWhenNoOutputPathConfigured(t *testing.T) {
    commands := []clicontract.Command{
        newFakeCommandWithSchedule("backup:run", &testSchedule{Minute: "0", Hour: "2"}),
    }

    _, err := runGenerateCommandWithConfiguration(
        t,
        commands,
        []string{
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
        },
        newStubConfiguration(nil),
    )
    if nil == err {
        t.Fatalf("expected error when no output path is configured, got nil")
    }

    if false == strings.Contains(err.Error(), "no output path configured") {
        t.Fatalf("expected error to mention missing output path, got: %v", err)
    }
}

func TestRunErrorsWhenLogsDirectoryMissingAndCommandWantsLogging(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("backup:run", &testSchedule{Minute: "0", Hour: "2"}),
    }

    _, err := runGenerateCommandWithConfiguration(
        t,
        commands,
        []string{
            "--out", outputPath,
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
        },
        newStubConfiguration(nil),
    )
    if nil == err {
        t.Fatalf("expected error when the logs directory is missing and a command wants logging, got nil")
    }

    if false == strings.Contains(err.Error(), "no logs directory is configured") {
        t.Fatalf("expected error to mention the missing logs directory, got: %v", err)
    }
}

func TestRunSucceedsWithoutLogsDirectoryWhenAllSchedulesDisableLogging(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("quiet:job", &testSchedule{
            Minute:      "0",
            Hour:        "2",
            LogDisabled: true,
        }),
    }

    _, err := runGenerateCommandWithConfiguration(
        t,
        commands,
        []string{
            "--out", outputPath,
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
        },
        newStubConfiguration(nil),
    )
    if nil != err {
        t.Fatalf("Run returned unexpected error when all schedules disable logging: %v", err)
    }

    body, _ := os.ReadFile(outputPath)
    if true == strings.Contains(string(body), " >> '") {
        t.Fatalf("expected no log redirection, got:\n%s", string(body))
    }
}

func TestRunCreatesLogsDirectoryWhenItDoesNotExist(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")
    logsDirectory := filepath.Join(tempDir, "var", "log", "cron")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("backup:run", &testSchedule{Minute: "0", Hour: "2"}),
    }

    _, err := runGenerateCommandWithConfiguration(
        t,
        commands,
        []string{
            "--out", outputPath,
            "--logs-directory", logsDirectory,
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "apache",
        },
        newStubConfiguration(nil),
    )
    if nil != err {
        t.Fatalf("Run returned unexpected error: %v", err)
    }

    info, statErr := os.Stat(logsDirectory)
    if nil != statErr {
        t.Fatalf("expected logs directory %q to exist after generate, got stat error: %v", logsDirectory, statErr)
    }
    if false == info.IsDir() {
        t.Fatalf("expected %q to be a directory", logsDirectory)
    }
}

func TestRunErrorsWhenLogsDirectoryCannotBeCreated(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")

    blockingFile := filepath.Join(tempDir, "blocking")
    if writeErr := os.WriteFile(blockingFile, []byte("placeholder"), 0o644); nil != writeErr {
        t.Fatalf("setup: could not create blocking file: %v", writeErr)
    }
    logsDirectory := filepath.Join(blockingFile, "logs")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("backup:run", &testSchedule{Minute: "0", Hour: "2"}),
    }

    _, err := runGenerateCommandWithConfiguration(
        t,
        commands,
        []string{
            "--out", outputPath,
            "--logs-directory", logsDirectory,
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "apache",
        },
        newStubConfiguration(nil),
    )
    if nil == err {
        t.Fatalf("expected error when logs directory cannot be created, got nil")
    }
    if false == strings.Contains(err.Error(), "could not create the logs directory") {
        t.Fatalf("expected error to mention logs directory creation failure, got: %v", err)
    }
}

func TestRunUsesDestinationFileParameterWhenFlagNotProvided(t *testing.T) {
    tempDir := t.TempDir()
    parameterOutputPath := filepath.Join(tempDir, "from-param.crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("backup:run", &testSchedule{Minute: "0", Hour: "2"}),
    }

    configuration := newStubConfiguration(map[string]string{
        ParameterDestinationFile: parameterOutputPath,
    })

    _, err := runGenerateCommandWithConfiguration(
        t,
        commands,
        []string{
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
        },
        configuration,
    )
    if nil != err {
        t.Fatalf("Run returned unexpected error: %v", err)
    }

    if _, statErr := os.Stat(parameterOutputPath); nil != statErr {
        t.Fatalf("expected file at %s sourced from ParameterDestinationFile, got: %v", parameterOutputPath, statErr)
    }
}

func TestRunUsesHeartbeatPathParameterWhenFlagNotProvided(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")
    parameterHeartbeatPath := filepath.Join(tempDir, "from-param-heartbeat.crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("backup:run", &testSchedule{Minute: "0", Hour: "2"}),
    }

    configuration := newStubConfiguration(map[string]string{
        ParameterHeartbeatPath: parameterHeartbeatPath,
    })

    _, err := runGenerateCommandWithConfiguration(
        t,
        commands,
        []string{
            "--out", outputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
        },
        configuration,
    )
    if nil != err {
        t.Fatalf("Run returned unexpected error: %v", err)
    }

    body, _ := os.ReadFile(outputPath)
    content := string(body)

    expectedHeartbeat := "* * * * * deploy /bin/touch " + parameterHeartbeatPath
    if false == strings.Contains(content, expectedHeartbeat) {
        t.Fatalf("expected heartbeat line %q sourced from ParameterHeartbeatPath in:\n%s", expectedHeartbeat, content)
    }
}

func TestRunAutoDerivesHeartbeatFromLogsDirectoryWhenOptInEnabled(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")
    logsDirectory := filepath.Join(tempDir, "logs")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("backup:run", &testSchedule{Minute: "0", Hour: "2"}),
    }

    configuration := newStubConfiguration(map[string]string{
        ParameterHeartbeatEnabled: "true",
    })

    _, err := runGenerateCommandWithConfiguration(
        t,
        commands,
        []string{
            "--out", outputPath,
            "--logs-directory", logsDirectory,
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "apache",
        },
        configuration,
    )
    if nil != err {
        t.Fatalf("Run returned unexpected error: %v", err)
    }

    body, _ := os.ReadFile(outputPath)
    content := string(body)

    expectedHeartbeat := "* * * * * apache /bin/touch " + filepath.Join(logsDirectory, "heartbeat.crontab")
    if false == strings.Contains(content, expectedHeartbeat) {
        t.Fatalf("expected auto-derived heartbeat line %q in:\n%s", expectedHeartbeat, content)
    }
}

func TestRunDoesNotAutoDeriveHeartbeatWhenOptInDisabled(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")
    logsDirectory := filepath.Join(tempDir, "logs")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("backup:run", &testSchedule{Minute: "0", Hour: "2"}),
    }

    configuration := newStubConfiguration(nil)

    _, err := runGenerateCommandWithConfiguration(
        t,
        commands,
        []string{
            "--out", outputPath,
            "--logs-directory", logsDirectory,
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "apache",
        },
        configuration,
    )
    if nil != err {
        t.Fatalf("Run returned unexpected error: %v", err)
    }

    body, _ := os.ReadFile(outputPath)
    content := string(body)

    if true == strings.Contains(content, "/bin/touch ") {
        t.Fatalf("expected no heartbeat line when ParameterHeartbeatEnabled is not set, got:\n%s", content)
    }
}

func TestRunPrefersExplicitHeartbeatPathOverAutoDerive(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")
    logsDirectory := filepath.Join(tempDir, "logs")
    explicitHeartbeatPath := filepath.Join(tempDir, "custom-heartbeat.crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("backup:run", &testSchedule{Minute: "0", Hour: "2"}),
    }

    configuration := newStubConfiguration(map[string]string{
        ParameterHeartbeatEnabled: "true",
        ParameterHeartbeatPath:        explicitHeartbeatPath,
    })

    _, err := runGenerateCommandWithConfiguration(
        t,
        commands,
        []string{
            "--out", outputPath,
            "--logs-directory", logsDirectory,
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "apache",
        },
        configuration,
    )
    if nil != err {
        t.Fatalf("Run returned unexpected error: %v", err)
    }

    body, _ := os.ReadFile(outputPath)
    content := string(body)

    expectedHeartbeat := "* * * * * apache /bin/touch " + explicitHeartbeatPath
    if false == strings.Contains(content, expectedHeartbeat) {
        t.Fatalf("expected explicit heartbeat line %q to win over auto-derive in:\n%s", expectedHeartbeat, content)
    }

    autoDerivedPath := filepath.Join(logsDirectory, "heartbeat.crontab")
    if true == strings.Contains(content, "/bin/touch "+autoDerivedPath) {
        t.Fatalf("expected auto-derived heartbeat line at %q NOT to appear when explicit is set, got:\n%s", autoDerivedPath, content)
    }
}

func TestRunErrorsWhenParameterUserEmptyAndNoFlag(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("backup:run", &testSchedule{Minute: "0", Hour: "2"}),
    }

    configuration := newStubConfiguration(map[string]string{
        ParameterUser: "",
    })

    _, err := runGenerateCommandWithConfiguration(
        t,
        commands,
        []string{
            "--out", outputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
        },
        configuration,
    )
    if nil == err {
        t.Fatalf("expected error when user cascade resolves to empty, got nil")
    }

    if false == strings.Contains(err.Error(), "has no user") {
        t.Fatalf("expected error to mention missing user, got: %v", err)
    }
    if false == strings.Contains(err.Error(), KeyUser) {
        t.Fatalf("expected error to mention the MELODY_CRON_USER key, got: %v", err)
    }
}

func TestRunUsesParameterUserAsHeartbeatUser(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")
    heartbeatPath := filepath.Join(tempDir, "heartbeat.crontab")

    configuration := newStubConfiguration(map[string]string{
        ParameterUser: "param-user",
    })

    _, err := runGenerateCommandWithConfiguration(
        t,
        nil,
        []string{
            "--out", outputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--heartbeat-path", heartbeatPath,
        },
        configuration,
    )
    if nil != err {
        t.Fatalf("Run returned unexpected error: %v", err)
    }

    body, _ := os.ReadFile(outputPath)
    content := string(body)

    expectedHeartbeat := "* * * * * param-user /bin/touch " + heartbeatPath
    if false == strings.Contains(content, expectedHeartbeat) {
        t.Fatalf("expected heartbeat to use ParameterUser %q in:\n%s", expectedHeartbeat, content)
    }
}

func TestRunAcceptsNilCommandProviderResult(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")

    stdout, err := runGenerateCommand(
        t,
        nil,
        []string{
            "--out", outputPath,
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
        },
    )
    if nil != err {
        t.Fatalf("Run returned unexpected error for nil commands: %v", err)
    }

    if false == strings.Contains(stdout, "nothing to write") {
        t.Fatalf("expected nothing-to-write message for nil commands, got: %q", stdout)
    }

    if _, statErr := os.Stat(outputPath); false == os.IsNotExist(statErr) {
        t.Fatalf("expected no file at %s for nil commands without heartbeat; statErr=%v", outputPath, statErr)
    }
}

func TestRunFallsBackToOsExecutableWhenBinaryNotConfigured(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("backup:run", &testSchedule{Minute: "0", Hour: "2"}),
    }

    _, err := runGenerateCommandWithConfiguration(
        t,
        commands,
        []string{
            "--out", outputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--user", "deploy",
        },
        newStubConfiguration(nil),
    )
    if nil != err {
        t.Fatalf("Run returned unexpected error: %v", err)
    }

    executable, executableErr := os.Executable()
    if nil != executableErr {
        t.Fatalf("could not resolve os.Executable for assertion: %v", executableErr)
    }
    expectedBinary, _ := filepath.Abs(executable)

    body, _ := os.ReadFile(outputPath)
    content := string(body)

    expectedFragment := expectedBinary + " backup:run"
    if false == strings.Contains(content, expectedFragment) {
        t.Fatalf("expected binary to fall back to os.Executable() %q in:\n%s", expectedFragment, content)
    }
}

func TestRunSucceedsWithoutBinaryWhenAllSchedulesHaveCommandOverride(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("wrapped:job", &testSchedule{
            Minute:  "0",
            Command: []string{"/usr/bin/flock", "-n", "/tmp/lock", "/opt/app", "wrapped"},
        }),
    }

    _, err := runGenerateCommandWithConfiguration(
        t,
        commands,
        []string{
            "--out", outputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--user", "deploy",
        },
        newStubConfiguration(nil),
    )
    if nil != err {
        t.Fatalf("Run returned unexpected error when every schedule sets Command: %v", err)
    }

    body, _ := os.ReadFile(outputPath)
    content := string(body)

    if true == strings.Contains(content, "/proc/self/exe") {
        t.Fatalf("expected no fallback binary token when all schedules set Command, got:\n%s", content)
    }
}

func TestRunHeartbeatCommandFlagOverridesHeartbeatPath(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")
    heartbeatPath := filepath.Join(tempDir, "heartbeat.crontab")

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
            "--heartbeat-path", heartbeatPath,
            "--heartbeat-command", "/usr/bin/curl",
            "--heartbeat-command", "-fsS",
            "--heartbeat-command", "https://example.com/ping",
        },
    )
    if nil != err {
        t.Fatalf("Run returned unexpected error: %v", err)
    }

    body, _ := os.ReadFile(outputPath)
    content := string(body)

    expectedLine := "* * * * * deploy /usr/bin/curl -fsS https://example.com/ping"
    if false == strings.Contains(content, expectedLine) {
        t.Fatalf("expected --heartbeat-command line in:\n%s", content)
    }

    if true == strings.Contains(content, "/bin/touch") {
        t.Fatalf("heartbeat-command must override heartbeat-path; /bin/touch must not appear in:\n%s", content)
    }
}

func TestRunHeartbeatOnlyMessageInStdout(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")
    heartbeatPath := filepath.Join(tempDir, "heartbeat.crontab")

    stdout, err := runGenerateCommand(
        t,
        nil,
        []string{
            "--out", outputPath,
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
            "--heartbeat-path", heartbeatPath,
        },
    )
    if nil != err {
        t.Fatalf("Run returned unexpected error: %v", err)
    }

    if false == strings.Contains(stdout, "heartbeat-only crontab") {
        t.Fatalf("expected heartbeat-only message in stdout, got: %q", stdout)
    }
}

func TestInstallTemplate_AddsToRegistry(t *testing.T) {
    command := newGenerateCommandForTest(nil)

    callCount := 0
    command.installTemplate(&fakeTemplate{name: "fake", content: "fake-output\n", called: &callCount})

    resolved, lookupErr := command.resolveTemplate("fake")
    if nil != lookupErr {
        t.Fatalf("expected to resolve fake template, got: %v", lookupErr)
    }
    if "fake" != resolved.Name() {
        t.Fatalf("resolved template name = %q, want %q", resolved.Name(), "fake")
    }
}

func TestResolveTemplateErrorsOnUnknownName(t *testing.T) {
    command := newGenerateCommandForTest(nil)

    _, lookupErr := command.resolveTemplate("nope")
    if nil == lookupErr {
        t.Fatalf("expected error for unknown template, got nil")
    }
    if false == strings.Contains(lookupErr.Error(), "nope") || false == strings.Contains(lookupErr.Error(), "crontab") {
        t.Fatalf("expected error to mention the unknown name and registered list, got: %v", lookupErr)
    }
}

func TestDefaultTemplateRegisteredOnConstruction(t *testing.T) {
    command := newGenerateCommandForTest(nil)

    resolved, lookupErr := command.resolveTemplate(TemplateNameCrontab)
    if nil != lookupErr {
        t.Fatalf("expected crontab template to be registered by default, got: %v", lookupErr)
    }
    if _, ok := resolved.(*CrontabTemplate); false == ok {
        t.Fatalf("default template = %T, want *CrontabTemplate", resolved)
    }
}

func TestRunDispatchesToTemplateFromFlag(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "out")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("billing:run", &testSchedule{Minute: "0"}),
    }

    _, runErr := runGenerateCommandWithRegistrar(
        t,
        commands,
        []string{
            "--out", outputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
            "--template", "json-cron",
        },
        func(command *GenerateCommand) {
            command.installTemplate(&fakeTemplate{name: "json-cron", content: "{\"jobs\":[]}\n"})
        },
    )
    if nil != runErr {
        t.Fatalf("Run returned unexpected error: %v", runErr)
    }

    body, readErr := os.ReadFile(outputPath)
    if nil != readErr {
        t.Fatalf("failed to read output: %v", readErr)
    }
    if "{\"jobs\":[]}\n" != string(body) {
        t.Fatalf("expected fake template output, got %q", string(body))
    }
}

func TestRunErrorsWhenTemplateNameUnknown(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "out")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("billing:run", &testSchedule{Minute: "0"}),
    }

    _, runErr := runGenerateCommand(
        t,
        commands,
        []string{
            "--out", outputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
            "--template", "k8s_cronjob",
        },
    )
    if nil == runErr {
        t.Fatalf("expected error for unknown template name, got nil")
    }
    if false == strings.Contains(runErr.Error(), "k8s_cronjob") {
        t.Fatalf("expected error to mention requested template name, got: %v", runErr)
    }
}

func TestRunRendersK8sTemplateWithImageAndNamespaceFlags(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "cron.yaml")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("outbox:dispatch", &testSchedule{Minute: "*/5"}),
    }

    _, runErr := runGenerateCommand(
        t,
        commands,
        []string{
            "--out", outputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
            "--template", "k8s",
            "--image", "registry/curatorium:latest",
            "--namespace", "curatorium",
            "--restart-policy", "Never",
        },
    )
    if nil != runErr {
        t.Fatalf("Run returned unexpected error: %v", runErr)
    }

    body, readErr := os.ReadFile(outputPath)
    if nil != readErr {
        t.Fatalf("failed to read output: %v", readErr)
    }

    content := string(body)
    expectedFragments := []string{
        "kind: CronJob",
        "name: \"outbox-dispatch\"",
        "namespace: \"curatorium\"",
        "schedule: \"*/5 * * * *\"",
        "image: \"registry/curatorium:latest\"",
        "restartPolicy: \"Never\"",
        "- \"outbox:dispatch\"",
    }
    for _, fragment := range expectedFragments {
        if false == strings.Contains(content, fragment) {
            t.Fatalf("expected rendered k8s manifest to contain %q, got:\n%s", fragment, content)
        }
    }
}

func TestRunK8sTemplateRejectsResourceNameCollisionAcrossDestinationFiles(t *testing.T) {
    tempDir := t.TempDir()
    defaultOutputPath := filepath.Join(tempDir, "cron.yaml")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("outbox:dispatch", &testSchedule{Minute: "0"}),
        newFakeCommandWithSchedule("outbox-dispatch", &testSchedule{
            Minute:          "0",
            DestinationFile: "other.yaml",
        }),
    }

    _, runErr := runGenerateCommand(
        t,
        commands,
        []string{
            "--out", defaultOutputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
            "--template", "k8s",
            "--image", "registry/curatorium:latest",
        },
    )
    if nil == runErr {
        t.Fatalf("expected an error when two commands map to the same k8s resource name across destination files, got nil")
    }

    if false == errors.Is(runErr, ErrK8sDuplicateName) {
        t.Fatalf("expected ErrK8sDuplicateName, got: %v", runErr)
    }

    if false == strings.Contains(runErr.Error(), "outbox-dispatch") {
        t.Fatalf("expected the error to name the colliding resource, got: %v", runErr)
    }
}

func TestRunK8sTemplateWarnsWhenHeartbeatConfigured(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "cron.yaml")
    heartbeatPath := filepath.Join(tempDir, "heartbeat.crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("outbox:dispatch", &testSchedule{Minute: "*/5"}),
    }

    stdout, runErr := runGenerateCommand(
        t,
        commands,
        []string{
            "--out", outputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
            "--template", "k8s",
            "--image", "registry/curatorium:latest",
            "--heartbeat-path", heartbeatPath,
        },
    )
    if nil != runErr {
        t.Fatalf("Run returned unexpected error: %v", runErr)
    }

    if false == strings.Contains(stdout, "heartbeat options are set but the k8s template ignores them") {
        t.Fatalf("expected a heartbeat-ignored warning for the k8s template, got: %q", stdout)
    }
}

func TestRunK8sTemplateIgnoresUnmatchedHeartbeatDestination(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "cron.yaml")
    heartbeatPath := filepath.Join(tempDir, "heartbeat.crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("outbox:dispatch", &testSchedule{Minute: "*/5"}),
    }

    stdout, runErr := runGenerateCommand(
        t,
        commands,
        []string{
            "--out", outputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
            "--template", "k8s",
            "--image", "registry/curatorium:latest",
            "--heartbeat-path", heartbeatPath,
            "--heartbeat-destination", "missing-crontab",
        },
    )
    if nil != runErr {
        t.Fatalf("k8s template must not fail on an unmatched --heartbeat-destination it declares ignored, got: %v", runErr)
    }

    if false == strings.Contains(stdout, "heartbeat options are set but the k8s template ignores them") {
        t.Fatalf("expected the heartbeat-ignored warning for the k8s template, got: %q", stdout)
    }

    body, readErr := os.ReadFile(outputPath)
    if nil != readErr {
        t.Fatalf("expected the k8s manifest to be written, got: %v", readErr)
    }
    if false == strings.Contains(string(body), "kind: CronJob") {
        t.Fatalf("expected a k8s CronJob manifest, got:\n%s", string(body))
    }
}

func TestRunK8sTemplateWithHeartbeatAndEmptyConfigurationWritesNothing(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "cron.yaml")
    heartbeatPath := filepath.Join(tempDir, "heartbeat.crontab")

    commands := []clicontract.Command{
        newFakePlainCommand("debug:router"),
    }

    stdout, runErr := runGenerateCommand(
        t,
        commands,
        []string{
            "--out", outputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
            "--template", "k8s",
            "--heartbeat-path", heartbeatPath,
        },
    )
    if nil != runErr {
        t.Fatalf("Run returned unexpected error: %v", runErr)
    }

    if _, statErr := os.Stat(outputPath); false == os.IsNotExist(statErr) {
        t.Fatalf("expected no file at %s for k8s template with an empty configuration; statErr=%v", outputPath, statErr)
    }

    if true == strings.Contains(stdout, "crontab") {
        t.Fatalf("k8s template output must not mention crontab, got: %q", stdout)
    }

    if false == strings.Contains(stdout, "heartbeat options are set but the k8s template ignores them") {
        t.Fatalf("expected the heartbeat-ignored warning for the k8s template, got: %q", stdout)
    }

    if false == strings.Contains(stdout, "nothing to write") {
        t.Fatalf("expected a 'nothing to write' message for the k8s template with an empty configuration, got: %q", stdout)
    }
}

func TestRunCrontabTemplateDoesNotWarnAboutHeartbeat(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")
    heartbeatPath := filepath.Join(tempDir, "heartbeat.crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("outbox:dispatch", &testSchedule{Minute: "*/5"}),
    }

    stdout, runErr := runGenerateCommand(
        t,
        commands,
        []string{
            "--out", outputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
            "--heartbeat-path", heartbeatPath,
        },
    )
    if nil != runErr {
        t.Fatalf("Run returned unexpected error: %v", runErr)
    }

    if true == strings.Contains(stdout, "the k8s template ignores them") {
        t.Fatalf("crontab template must not emit the k8s heartbeat warning, got: %q", stdout)
    }
}

func TestRunK8sTemplateErrorsWhenImageMissing(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "cron.yaml")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("outbox:dispatch", &testSchedule{Minute: "*/5"}),
    }

    _, runErr := runGenerateCommand(
        t,
        commands,
        []string{
            "--out", outputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
            "--template", "k8s",
        },
    )
    if nil == runErr {
        t.Fatalf("expected error when k8s template runs without an image, got nil")
    }
    if false == strings.Contains(runErr.Error(), "image") {
        t.Fatalf("expected error to mention the missing image, got: %v", runErr)
    }
}

func TestRunK8sTemplateSuffixesNamesForMultiInstanceCommand(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "cron.yaml")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("outbox:dispatch", &testSchedule{Minute: "*/5", Instances: 2}),
    }

    _, runErr := runGenerateCommand(
        t,
        commands,
        []string{
            "--out", outputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
            "--template", "k8s",
            "--image", "registry/curatorium:latest",
        },
    )
    if nil != runErr {
        t.Fatalf("Run returned unexpected error for a multi-instance command: %v", runErr)
    }

    body, readErr := os.ReadFile(outputPath)
    if nil != readErr {
        t.Fatalf("failed to read output: %v", readErr)
    }

    content := string(body)
    for _, fragment := range []string{"name: \"outbox-dispatch-1\"", "name: \"outbox-dispatch-2\""} {
        if false == strings.Contains(content, fragment) {
            t.Fatalf("expected per-instance suffixed CronJob name %q, got:\n%s", fragment, content)
        }
    }

    if 2 != strings.Count(content, "kind: CronJob") {
        t.Fatalf("expected two CronJob documents for a two-instance command, got:\n%s", content)
    }
}

func TestRunK8sTemplateWithHeartbeatAndNoUserSucceedsAndWarns(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "cron.yaml")
    heartbeatPath := filepath.Join(tempDir, "heartbeat.crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("outbox:dispatch", &testSchedule{Minute: "*/5"}),
    }

    stdout, runErr := runGenerateCommand(
        t,
        commands,
        []string{
            "--out", outputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--template", "k8s",
            "--image", "registry/curatorium:latest",
            "--heartbeat-path", heartbeatPath,
        },
    )
    if nil != runErr {
        t.Fatalf("Run returned unexpected error for a heartbeat-configured k8s run without a user: %v", runErr)
    }

    if true == errors.Is(runErr, ErrHeartbeatUserMissing) {
        t.Fatalf("k8s ignores the heartbeat; it must not demand a user, got: %v", runErr)
    }

    if false == strings.Contains(stdout, "heartbeat options are set but the k8s template ignores them") {
        t.Fatalf("expected the heartbeat-ignored warning for the k8s template, got: %q", stdout)
    }
}

func TestRunK8sTemplateSucceedsWithoutLogsDirectory(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "cron.yaml")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("outbox:dispatch", &testSchedule{Minute: "*/5"}),
    }

    _, runErr := runGenerateCommand(
        t,
        commands,
        []string{
            "--out", outputPath,
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
            "--template", "k8s",
            "--image", "registry/curatorium:latest",
        },
    )
    if nil != runErr {
        t.Fatalf("Run returned unexpected error for a k8s run without --logs-directory: %v", runErr)
    }

    if true == errors.Is(runErr, ErrNoLogsDirectory) {
        t.Fatalf("k8s does not redirect to log files; it must not demand a logs directory, got: %v", runErr)
    }

    body, readErr := os.ReadFile(outputPath)
    if nil != readErr {
        t.Fatalf("failed to read output: %v", readErr)
    }

    if false == strings.Contains(string(body), "kind: CronJob") {
        t.Fatalf("expected a CronJob manifest, got:\n%s", string(body))
    }
}

func TestRunErrorsWhenHeartbeatEnabledWithoutUser(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")
    heartbeatPath := filepath.Join(tempDir, "heartbeat")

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
            "--heartbeat-path", heartbeatPath,
        },
    )
    if nil == err {
        t.Fatalf("expected pre-flight error when heartbeat is enabled but no user is configured, got nil")
    }

    if false == strings.Contains(err.Error(), "heartbeat") || false == strings.Contains(err.Error(), "user") {
        t.Fatalf("expected error to mention heartbeat and user, got: %v", err)
    }
}

func TestRunCascadesParameterWhenOutFlagIsEmpty(t *testing.T) {
    tempDir := t.TempDir()
    parameterOutputPath := filepath.Join(tempDir, "from-parameter-crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("backup:run", &testSchedule{Minute: "0", Hour: "2"}),
    }

    configuration := newStubConfiguration(map[string]string{
        ParameterDestinationFile: parameterOutputPath,
        ParameterLogsDirectory:   filepath.Join(tempDir, "param-logs"),
        ParameterUser:            "deploy",
    })

    _, err := runGenerateCommandWithConfiguration(
        t,
        commands,
        []string{
            "--out", "",
            "--binary", "/usr/local/bin/fakeapp",
        },
        configuration,
    )
    if nil != err {
        t.Fatalf("Run returned unexpected error when --out is empty and parameter is set: %v", err)
    }

    if _, statErr := os.Stat(parameterOutputPath); nil != statErr {
        t.Fatalf("expected crontab at parameter destination %s, got: %v", parameterOutputPath, statErr)
    }
}

func TestRunCrontabNoUserTemplateWithHeartbeatAndNoUserSucceeds(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")
    heartbeatPath := filepath.Join(tempDir, "heartbeat.crontab")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("outbox:dispatch", &testSchedule{Minute: "*/5"}),
    }

    _, runErr := runGenerateCommand(
        t,
        commands,
        []string{
            "--out", outputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--template", "crontab-no-user",
            "--heartbeat-path", heartbeatPath,
        },
    )

    if true == errors.Is(runErr, ErrHeartbeatUserMissing) {
        t.Fatalf("the crontab-no-user dialect has no user column; it must not demand a user")
    }
    if nil != runErr {
        t.Fatalf("Run returned unexpected error: %v", runErr)
    }
}

func TestGenerateCommand_JsonFormatRendersOneDocument(t *testing.T) {
    tempDir := t.TempDir()

    stdout, runErr := runGenerateCommand(
        t,
        []clicontract.Command{newFakeCommandWithSchedule("report:daily", &testSchedule{Minute: "0"})},
        []string{
            "--out", filepath.Join(tempDir, "crontab"),
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
            "--format=json",
        },
    )
    if nil != runErr {
        t.Fatalf("run: %v", runErr)
    }

    var document map[string]any
    if unmarshalErr := json.Unmarshal([]byte(stdout), &document); nil != unmarshalErr {
        t.Fatalf("the output is not one json document: %v; got %q", unmarshalErr, stdout)
    }

    meta, hasMeta := document["meta"].(map[string]any)
    if false == hasMeta {
        t.Fatalf("the document carries no meta, got %q", stdout)
    }

    if "melody:cron:generate" != meta["command"] {
        t.Fatalf("meta.command = %v", meta["command"])
    }

    data, hasData := document["data"].(map[string]any)
    if false == hasData {
        t.Fatalf("the document carries no data, got %q", stdout)
    }

    writes, hasWrites := data["writes"].([]any)
    if false == hasWrites || 0 == len(writes) {
        t.Fatalf("expected the write summary inside the document, got %v", data)
    }
}

func TestGenerateCommand_JsonNamesTheDestinationsWrittenBeforeTheFailure(t *testing.T) {
    tempDir := t.TempDir()

    blockingFile := filepath.Join(tempDir, "blocked")
    if writeErr := os.WriteFile(blockingFile, []byte("not a directory"), 0o644); nil != writeErr {
        t.Fatalf("failed to place the blocking file: %v", writeErr)
    }

    commands := []clicontract.Command{
        newFakeCommandWithConfig("a:first", EntryConfig{
            Schedule:        &Schedule{Minute: "0"},
            DestinationFile: filepath.Join(tempDir, "a-crontab"),
        }),
        newFakeCommandWithConfig("b:second", EntryConfig{
            Schedule:        &Schedule{Minute: "0"},
            DestinationFile: filepath.Join(blockingFile, "b-crontab"),
        }),
    }

    stdout, runErr := runGenerateCommand(
        t,
        commands,
        []string{
            "--out", filepath.Join(tempDir, "crontab"),
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
            "--format=json",
        },
    )

    if nil == runErr {
        t.Fatalf("expected the unwritable destination to fail the run, got %q", stdout)
    }

    document := struct {
        Data struct {
            Writes []struct {
                Destination string `json:"destination"`
            } `json:"writes"`
        } `json:"data"`
    }{}
    if decodeErr := json.Unmarshal([]byte(stdout), &document); nil != decodeErr {
        t.Fatalf("expected one json document on a partial run, got %q: %v", stdout, decodeErr)
    }

    if 1 != len(document.Data.Writes) {
        t.Fatalf("expected the destination written before the failure, got %#v in %q", document.Data.Writes, stdout)
    }

    if filepath.Join(tempDir, "a-crontab") != document.Data.Writes[0].Destination {
        t.Fatalf("expected the first destination to be named, got %q", document.Data.Writes[0].Destination)
    }
}

func TestGenerateCommand_JsonReportsTheFailureAndWhatWasAlreadyWritten(t *testing.T) {
    tempDir := t.TempDir()

    stdout, runErr := runGenerateCommand(
        t,
        []clicontract.Command{
            newFakeCommandWithSchedule("product:list", &testSchedule{Minute: "0", Hour: "3"}),
        },
        []string{
            "--out", filepath.Join(tempDir, "crontab"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
            "--format=json",
        },
    )

    if nil == runErr {
        t.Fatalf("expected the missing logs-directory to fail the run, got %q", stdout)
    }

    document := struct {
        Data struct {
            Writes []map[string]any `json:"writes"`
        } `json:"data"`
        Error *struct {
            Code    string         `json:"code"`
            Message string         `json:"message"`
            Details map[string]any `json:"details"`
            Cause   *struct {
                Message string              `json:"message"`
                Details map[string][]string `json:"details"`
            } `json:"cause"`
        } `json:"error"`
    }{}
    if decodeErr := json.Unmarshal([]byte(stdout), &document); nil != decodeErr {
        t.Fatalf("expected one json document on a failed run, got %q: %v", stdout, decodeErr)
    }

    if nil == document.Error {
        t.Fatalf("expected the failure inside the envelope, got %q", stdout)
    }

    if "cron.generateFailed" != document.Error.Code {
        t.Fatalf("expected the generate-failed code, got %q", document.Error.Code)
    }

    if nil == document.Error.Cause {
        t.Fatalf("expected the failure to carry its cause, got %q", stdout)
    }

    if false == strings.Contains(document.Error.Cause.Message, "logs-directory") {
        t.Fatalf("expected the cause to name the missing logs-directory, got %q", document.Error.Cause.Message)
    }

    if nil == document.Error.Details {
        t.Fatalf("expected the failure details to be an object, got %q", stdout)
    }

    if 0 == len(document.Error.Cause.Details["chain"]) {
        t.Fatalf("expected the cause chain inside the failure, got %q", stdout)
    }

    if false == strings.Contains(document.Error.Cause.Details["chain"][0], "logs-directory") {
        t.Fatalf("expected the chain to start at the failure itself, got %v", document.Error.Cause.Details["chain"])
    }

    if nil == document.Data.Writes {
        t.Fatalf("expected an empty writes array on a failed run, got %q", stdout)
    }

    successStdout, successErr := runGenerateCommand(
        t,
        []clicontract.Command{
            newFakeCommandWithSchedule("product:list", &testSchedule{Minute: "0", Hour: "3"}),
        },
        []string{
            "--out", filepath.Join(tempDir, "crontab"),
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
            "--format=json",
        },
    )
    if nil != successErr {
        t.Fatalf("expected the successful run to stay successful, got %v", successErr)
    }

    successDocument := struct {
        Error *struct {
            Code string `json:"code"`
        } `json:"error"`
    }{}
    if decodeErr := json.Unmarshal([]byte(successStdout), &successDocument); nil != decodeErr {
        t.Fatalf("failed to decode the document: %v, got %q", decodeErr, successStdout)
    }

    if nil != successDocument.Error {
        t.Fatalf("expected no error on a successful run, got %q", successStdout)
    }
}

func TestGenerateCommand_TheTextBranchNamesWhatItProducedBeforeFailing(t *testing.T) {
    var stdout bytes.Buffer
    commandContext := parsedContextValues{WriterValue: &stdout}.parse()

    runErr := newGenerateCommandForTest(NewConfiguration()).reportWrites(
        commandContext,
        output.Options{Format: output.FormatTable},
        time.Now(),
        []destinationWrite{{Destination: "/etc/cron.d/app", Entries: 3}},
        []string{"/etc/cron.d/app-retired", "/etc/cron.d/app-moved"},
        "",
        nil,
        errors.New("the sweep stopped part way through"),
    )

    if nil == runErr {
        t.Fatal("the run's own failure must stay the verdict")
    }

    rendered := stdout.String()

    for _, expected := range []string{
        "pruned /etc/cron.d/app-retired",
        "pruned /etc/cron.d/app-moved",
        "wrote 3 entries to /etc/cron.d/app",
    } {
        if false == strings.Contains(rendered, expected) {
            t.Fatalf("the failed run does not report %q, got: %q", expected, rendered)
        }
    }
}

func TestGenerateCommand_AcceptsTheStandardVerbosityFlag(t *testing.T) {
    tempDir := t.TempDir()

    _, runErr := runGenerateCommand(
        t,
        []clicontract.Command{newFakeCommandWithSchedule("report:daily", &testSchedule{Minute: "0"})},
        []string{
            "--out", filepath.Join(tempDir, "crontab"),
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
            "--verbosity=1",
        },
    )
    if nil != runErr {
        t.Fatalf("expected the standard verbosity flag to be accepted, got %v", runErr)
    }
}

func TestErrorDetailsOf_CarriesTheFailuresOwnContext(t *testing.T) {
    runErr := exception.NewError(
        "the cron manifest could not be renamed into place",
        exceptioncontract.Context{"destination": "/etc/cron.d/app", "source": "/tmp/app.tmp"},
        errors.New("permission denied"),
    )

    details := errorDetailsOf(runErr)

    if "/etc/cron.d/app" != details["destination"] {
        t.Fatalf("expected the failure's own context in the details, got %#v", details)
    }

    if "/tmp/app.tmp" != details["source"] {
        t.Fatalf("expected the failure's own context in the details, got %#v", details)
    }
}

func TestErrorDetailsOf_KeepsAnObjectWithoutAContext(t *testing.T) {
    details := errorDetailsOf(errors.New("bare failure"))

    if nil == details {
        t.Fatal("expected an empty object rather than nil")
    }

    if 0 != len(details) {
        t.Fatalf("expected the details to be empty for a bare failure, got %#v", details)
    }
}

func TestErrorCauseOf_StartsAtTheFailureAndCarriesTheChain(t *testing.T) {
    runErr := exception.NewError(
        "the cron manifest could not be renamed into place",
        nil,
        errors.New("permission denied"),
    )

    cause := errorCauseOf(runErr)
    if nil == cause {
        t.Fatal("expected the failure to carry its cause")
    }

    if false == strings.Contains(cause.Message, "could not be renamed") {
        t.Fatalf("expected the cause to be the failure's own sentence, got %q", cause.Message)
    }

    chain, isChain := cause.Details["chain"].([]string)
    if false == isChain || 2 > len(chain) {
        t.Fatalf("expected the whole chain beneath the failure, got %#v", cause.Details)
    }

    if false == strings.Contains(strings.Join(chain, " | "), "permission denied") {
        t.Fatalf("expected the chain to reach the bottom, got %#v", chain)
    }
}

func TestErrorCauseOf_AnswersNothingForAFailureWithoutACause(t *testing.T) {
    if nil != errorCauseOf(nil) {
        t.Fatal("expected no cause for a nil failure")
    }
}

func TestRunAnchorsARelativeParameterPathAtTheProjectDirectory(t *testing.T) {
    projectDirectory := t.TempDir()
    workingDirectory := t.TempDir()

    t.Chdir(workingDirectory)

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("backup:run", &testSchedule{Minute: "0", Hour: "2"}),
    }

    configuration := newStubConfigurationWithProjectDirectory(
        map[string]string{
            ParameterUser:            "deploy",
            ParameterBinary:          "/opt/melody/app",
            ParameterDestinationFile: filepath.Join("var", "cron", "crontab"),
            ParameterLogsDirectory:   filepath.Join("var", "log", "cron"),
        },
        projectDirectory,
    )

    _, runErr := runGenerateCommandWithConfiguration(t, commands, nil, configuration)
    if nil != runErr {
        t.Fatalf("Run returned unexpected error: %v", runErr)
    }

    anchoredDestination := filepath.Join(projectDirectory, "var", "cron", "crontab")
    if _, statErr := os.Stat(anchoredDestination); nil != statErr {
        t.Fatalf("expected the relative parameter path under the project directory: %v", statErr)
    }

    if _, statErr := os.Stat(filepath.Join(workingDirectory, "var", "cron", "crontab")); nil == statErr {
        t.Fatal("expected nothing written under the working directory")
    }

    body, _ := os.ReadFile(anchoredDestination)
    if false == strings.Contains(string(body), filepath.Join(projectDirectory, "var", "log", "cron")) {
        t.Fatalf("expected the logs directory anchored at the project directory too, got:\n%s", string(body))
    }
}

func TestRunKeepsARelativeFlagPathRelativeToTheWorkingDirectory(t *testing.T) {
    projectDirectory := t.TempDir()
    workingDirectory := t.TempDir()

    t.Chdir(workingDirectory)

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("backup:run", &testSchedule{Minute: "0", Hour: "2"}),
    }

    configuration := newStubConfigurationWithProjectDirectory(
        map[string]string{
            ParameterUser:          "deploy",
            ParameterBinary:        "/opt/melody/app",
            ParameterLogsDirectory: filepath.Join(projectDirectory, "var", "log", "cron"),
        },
        projectDirectory,
    )

    _, runErr := runGenerateCommandWithConfiguration(
        t,
        commands,
        []string{"--out", filepath.Join("var", "cron", "crontab")},
        configuration,
    )
    if nil != runErr {
        t.Fatalf("Run returned unexpected error: %v", runErr)
    }

    if _, statErr := os.Stat(filepath.Join(workingDirectory, "var", "cron", "crontab")); nil != statErr {
        t.Fatalf("expected the flag path to follow the working directory: %v", statErr)
    }

    if _, statErr := os.Stat(filepath.Join(projectDirectory, "var", "cron", "crontab")); nil == statErr {
        t.Fatal("expected the flag path not to be anchored at the project directory")
    }
}

func TestRun_RefusesAMalformedHeartbeatOptIn(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")
    logsDirectory := filepath.Join(tempDir, "logs")

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("backup:run", &testSchedule{Minute: "0", Hour: "2"}),
    }

    configuration := newStubConfiguration(map[string]string{
        ParameterHeartbeatEnabled: "ture",
    })

    _, err := runGenerateCommandWithConfiguration(
        t,
        commands,
        []string{
            "--out", outputPath,
            "--logs-directory", logsDirectory,
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "apache",
        },
        configuration,
    )
    if nil == err {
        t.Fatal("a heartbeat opt-in that does not hold a boolean must fail generation, not silently disable the heartbeat")
    }

    reported, isReported := err.(*exception.Error)
    if false == isReported {
        t.Fatalf("expected an exception error, got %T", err)
    }

    if ParameterHeartbeatEnabled != reported.Context()["parameter"] {
        t.Fatalf("the refusal must name the parameter, got %v", reported.Context()["parameter"])
    }
}

func TestGenerateCommand_ConfigurationResolvesThroughTheRunScope(t *testing.T) {
    containerConfiguration := newGenerateTestConfiguration(t)
    scopeConfiguration := newGenerateTestConfiguration(t)

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    serviceContainer.MustRegister(
        melodyconfig.ServiceConfig,
        func(resolver containercontract.Resolver) (configcontract.Configuration, error) {
            return containerConfiguration, nil
        },
        container.RegisterOptions{},
    )

    scope := serviceContainer.NewScope()
    defer func() {
        _ = scope.CloseWithContext(context.Background())
    }()
    scope.MustOverrideProtectedInstance(melodyconfig.ServiceConfig, scopeConfiguration, container.OverrideOptions{})

    runtimeInstance := runtime.NewRun(context.Background(), scope)

    resolved, resolveErr := configurationFromRuntime(runtimeInstance)
    if nil != resolveErr {
        t.Fatalf("resolve: %v", resolveErr)
    }

    if scopeConfiguration != resolved {
        t.Fatal("expected the generator to honour the run scope's configuration, not the container's")
    }
}

func TestGenerateCommand_ARegisteredNoUserDialectNeedsNoUserForTheHeartbeat(t *testing.T) {
    directory := t.TempDir()

    _, runErr := runGenerateCommandWithRegistrar(
        t,
        []clicontract.Command{newFakeCommandWithSchedule("job:probe", &testSchedule{Minute: "0", Hour: "*"})},
        []string{
            "--out", filepath.Join(directory, "crontab"),
            "--logs-directory", directory,
            "--binary", "/usr/bin/app",
            "--template", "kubernetes-probe",
            "--heartbeat-path", filepath.Join(directory, "heartbeat.crontab"),
        },
        func(command *GenerateCommand) {
            command.installTemplate(&noUserColumnTemplate{})
        },
    )

    if nil != runErr {
        t.Fatalf("a dialect that renders no user column must not demand a user, got: %v", runErr)
    }
}

type generateTestEnvironmentSource struct {
    values map[string]string
}

func (instance *generateTestEnvironmentSource) Load(ctx context.Context) (map[string]string, error) {
    copied := make(map[string]string, len(instance.values))
    for key, value := range instance.values {
        copied[key] = value
    }

    return copied, nil
}

func newGenerateTestConfiguration(t *testing.T) configcontract.Configuration {
    t.Helper()

    environment, environmentErr := melodyconfig.NewEnvironment(
        context.Background(),
        &generateTestEnvironmentSource{
            values: map[string]string{
                melodyconfig.EnvironmentNameKey: melodyconfig.EnvironmentDevelopment,
            },
        },
    )
    if nil != environmentErr {
        t.Fatalf("environment: %v", environmentErr)
    }

    configuration, configurationErr := melodyconfig.NewConfiguration(environment, t.TempDir(), melodyconfig.ConfigurationConfig{})
    if nil != configurationErr {
        t.Fatalf("configuration: %v", configurationErr)
    }

    return configuration
}

type noUserColumnTemplate struct{}

func (instance *noUserColumnTemplate) Name() string {
    return "kubernetes-probe"
}

func (instance *noUserColumnTemplate) Render(entries []Entry, options RenderOptions) (string, error) {
    lines := []string{instance.OwnershipMarker(options.ApplicationName)}
    for _, entry := range entries {
        lines = append(lines, entry.Name+" "+strings.Join(entry.Command, " "))
    }

    return strings.Join(lines, "\n") + "\n", nil
}

func (instance *noUserColumnTemplate) OwnershipMarker(applicationName string) string {
    return "# melody-cron-probe"
}

func (instance *noUserColumnTemplate) RendersUserColumn() bool {
    return false
}

func TestRunK8sTemplateCreatesNoLogsDirectory(t *testing.T) {
    tempDir := t.TempDir()
    logsDirectory := filepath.Join(tempDir, "logs")

    if _, runErr := runGenerateCommand(
        t,
        []clicontract.Command{
            newFakeCommandWithSchedule("outbox:dispatch", &testSchedule{Minute: "*/5"}),
        },
        []string{
            "--out", filepath.Join(tempDir, "cron.yaml"),
            "--logs-directory", logsDirectory,
            "--binary", "/usr/local/bin/fakeapp",
            "--template", "k8s",
            "--image", "registry.example/app:1",
        },
    ); nil != runErr {
        t.Fatalf("Run returned unexpected error: %v", runErr)
    }

    if _, statErr := os.Stat(logsDirectory); false == errors.Is(statErr, os.ErrNotExist) {
        t.Fatalf("expected no logs directory for a template that writes no log file, got %v", statErr)
    }
}

func TestRunK8sHeartbeatWarningReachesTheJsonEnvelope(t *testing.T) {
    tempDir := t.TempDir()

    stdout, runErr := runGenerateCommand(
        t,
        []clicontract.Command{
            newFakeCommandWithConfig("reports:daily", EntryConfig{
                Schedule: &Schedule{Minute: "0", Hour: "3"},
            }),
        },
        []string{
            "--out", filepath.Join(tempDir, "cronjobs.yaml"),
            "--template", "k8s",
            "--image", "registry.example/app:1",
            "--heartbeat-path", filepath.Join(tempDir, "heartbeat.crontab"),
            "--user", "deploy",
            "--format=json",
        },
    )
    if nil != runErr {
        t.Fatalf("expected the ignored heartbeat to warn rather than fail, got %v", runErr)
    }

    document := struct {
        Warnings []struct {
            Code string `json:"code"`
        } `json:"warnings"`
    }{}
    if decodeErr := json.Unmarshal([]byte(stdout), &document); nil != decodeErr {
        t.Fatalf("the envelope did not parse: %v, got %q", decodeErr, stdout)
    }

    found := false
    for _, warning := range document.Warnings {
        if "cron.heartbeatIgnored" == warning.Code {
            found = true
        }
    }

    if false == found {
        t.Fatalf("expected the cron.heartbeatIgnored warning inside the envelope, got %q", stdout)
    }
}

func TestRun_RefusesAMalformedHeartbeatOptInUnderK8s(t *testing.T) {
    tempDir := t.TempDir()

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("backup:run", &testSchedule{Minute: "0", Hour: "2"}),
    }

    configuration := newStubConfiguration(map[string]string{
        ParameterHeartbeatEnabled: "ture",
    })

    _, err := runGenerateCommandWithConfiguration(
        t,
        commands,
        []string{
            "--out", filepath.Join(tempDir, "cronjobs.yaml"),
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--template", "k8s",
            "--image", "registry.example/app:1",
        },
        configuration,
    )
    if nil == err {
        t.Fatal("a malformed heartbeat opt-in must fail generation under the k8s template too")
    }

    reported, isReported := err.(*exception.Error)
    if false == isReported {
        t.Fatalf("expected an exception error, got %T", err)
    }

    if ParameterHeartbeatEnabled != reported.Context()["parameter"] {
        t.Fatalf("the refusal must name the parameter, got %v", reported.Context()["parameter"])
    }
}

func TestRunK8sTemplateDoesNotAutoDeriveAHeartbeat(t *testing.T) {
    tempDir := t.TempDir()

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("backup:run", &testSchedule{Minute: "0", Hour: "2"}),
    }

    configuration := newStubConfiguration(map[string]string{
        ParameterHeartbeatEnabled: "true",
    })

    stdout, runErr := runGenerateCommandWithConfiguration(
        t,
        commands,
        []string{
            "--out", filepath.Join(tempDir, "cronjobs.yaml"),
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--template", "k8s",
            "--image", "registry.example/app:1",
        },
        configuration,
    )
    if nil != runErr {
        t.Fatalf("Run returned unexpected error: %v", runErr)
    }

    if true == strings.Contains(stdout, "the k8s template ignores them") {
        t.Fatalf("expected no heartbeat to be derived for the k8s template, got: %q", stdout)
    }
}

func TestRunAnchorsARelativeBinaryParameterAtTheProjectDirectory(t *testing.T) {
    projectDirectory := t.TempDir()
    workingDirectory := t.TempDir()

    t.Chdir(workingDirectory)

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("backup:run", &testSchedule{Minute: "0", Hour: "2"}),
    }

    configuration := newStubConfigurationWithProjectDirectory(
        map[string]string{
            ParameterUser:            "deploy",
            ParameterBinary:          filepath.Join("bin", "app"),
            ParameterDestinationFile: filepath.Join(projectDirectory, "var", "cron", "crontab"),
            ParameterLogsDirectory:   filepath.Join(projectDirectory, "var", "log", "cron"),
        },
        projectDirectory,
    )

    _, runErr := runGenerateCommandWithConfiguration(t, commands, nil, configuration)
    if nil != runErr {
        t.Fatalf("Run returned unexpected error: %v", runErr)
    }

    body, _ := os.ReadFile(filepath.Join(projectDirectory, "var", "cron", "crontab"))
    if false == strings.Contains(string(body), filepath.Join(projectDirectory, "bin", "app")+" backup:run") {
        t.Fatalf("expected the relative binary parameter anchored at the project directory, got:\n%s", string(body))
    }
}

func TestRunKeepsARelativeBinaryFlagRelativeToTheWorkingDirectory(t *testing.T) {
    projectDirectory := t.TempDir()
    workingDirectory := t.TempDir()

    t.Chdir(workingDirectory)

    commands := []clicontract.Command{
        newFakeCommandWithSchedule("backup:run", &testSchedule{Minute: "0", Hour: "2"}),
    }

    configuration := newStubConfigurationWithProjectDirectory(
        map[string]string{
            ParameterUser:            "deploy",
            ParameterBinary:          "/opt/melody/app",
            ParameterDestinationFile: filepath.Join(projectDirectory, "var", "cron", "crontab"),
            ParameterLogsDirectory:   filepath.Join(projectDirectory, "var", "log", "cron"),
        },
        projectDirectory,
    )

    _, runErr := runGenerateCommandWithConfiguration(t, commands, []string{"--binary", filepath.Join("bin", "app")}, configuration)
    if nil != runErr {
        t.Fatalf("Run returned unexpected error: %v", runErr)
    }

    body, _ := os.ReadFile(filepath.Join(projectDirectory, "var", "cron", "crontab"))
    if false == strings.Contains(string(body), filepath.Join(workingDirectory, "bin", "app")+" backup:run") {
        t.Fatalf("expected the relative binary flag resolved against the working directory, got:\n%s", string(body))
    }

    if true == strings.Contains(string(body), filepath.Join(projectDirectory, "bin", "app")) {
        t.Fatalf("a flag path must not be anchored at the project directory, got:\n%s", string(body))
    }
}

func TestResolveGeneratorConfig_DefaultsTheDirectoryModeAndRefusesOneOutsideTheRuleNamingTheField(t *testing.T) {
    if generator, resolveErr := resolveGeneratorConfig(GeneratorConfig{}); nil != resolveErr || 0o755 != generator.directoryMode || 0o755 != DefaultGeneratorDirectoryMode {
        t.Fatalf("expected the absent mode to resolve to 0755, got %v, %v", generator, resolveErr)
    }

    if generator, resolveErr := resolveGeneratorConfig(GeneratorConfig{DirectoryMode: 0o700, LogsDirectoryCheckDisabled: true}); nil != resolveErr || 0o700 != generator.directoryMode || false == generator.logsDirectoryCheckDisabled {
        t.Fatalf("expected the owner-only mode and the door kept, got %v, %v", generator, resolveErr)
    }

    for _, mode := range []os.FileMode{0o600, 0o500, 0o1755, os.ModeDir | 0o755} {
        _, resolveErr := resolveGeneratorConfig(GeneratorConfig{DirectoryMode: mode})

        var melodyErr *exception.Error
        if false == errors.As(resolveErr, &melodyErr) || "ModuleConfig.Generator.DirectoryMode" != melodyErr.Context()["field"] {
            t.Fatalf("%#o: expected the refusal naming the field, got %v", uint32(mode), resolveErr)
        }
    }
}

func TestGenerateCommand_LogsDirectoryCheckDisabledReachesTheRun(t *testing.T) {
    withLogDirectoryOwnership(t, 0, knownAccount)

    directory := t.TempDir()
    configuration := buildConfigurationFromFakeCommands([]clicontract.Command{newFakeCommandWithConfig("reports:daily", EntryConfig{Schedule: &Schedule{Minute: "0"}, User: "uma"})})
    arguments := []string{"--out=" + filepath.Join(directory, "app.crontab"), "--logs-directory=" + filepath.Join(directory, "logs"), "--user=deploy", "--binary=/usr/local/bin/app"}

    if _, runErr := dispatchGenerateCommand(newGenerateCommand(configuration, nil, defaultResolvedGenerator()), nil, arguments); false == errors.Is(runErr, ErrLogsDirectoryNotWritable) {
        t.Fatalf("expected the judgement to refuse the missing root, got %v", runErr)
    }

    generator, _ := resolveGeneratorConfig(GeneratorConfig{LogsDirectoryCheckDisabled: true})
    if _, runErr := dispatchGenerateCommand(newGenerateCommand(configuration, nil, generator), nil, arguments); nil != runErr {
        t.Fatalf("expected the door to skip the judgement, got %v", runErr)
    }
}

func TestGenerateCommand_LogsDirectoryCheckDisabledReachesTheSubdirectoryJudgement(t *testing.T) {
    withLogDirectoryOwnership(t, 0, knownAccount)

    previousGroups := logDirectoryGroupIds
    t.Cleanup(func() { logDirectoryGroupIds = previousGroups })
    logDirectoryGroupIds = func(*user.User) ([]string, error) { return []string{}, nil }

    directory := t.TempDir()
    logsDirectory := filepath.Join(directory, "logs")
    if mkdirErr := os.MkdirAll(filepath.Join(logsDirectory, "shared"), 0o750); nil != mkdirErr {
        t.Fatalf("mkdir: %v", mkdirErr)
    }

    if chmodErr := os.Chmod(logsDirectory, 0o777); nil != chmodErr {
        t.Fatalf("chmod: %v", chmodErr)
    }

    if chmodErr := os.Chmod(filepath.Join(logsDirectory, "shared"), 0o750); nil != chmodErr {
        t.Fatalf("chmod: %v", chmodErr)
    }

    configuration := buildConfigurationFromFakeCommands([]clicontract.Command{newFakeCommandWithConfig("reports:daily", EntryConfig{Schedule: &Schedule{Minute: "0"}, User: "uma", LogFileName: "shared/daily.log"})})
    arguments := []string{"--out=" + filepath.Join(directory, "app.crontab"), "--logs-directory=" + logsDirectory, "--user=deploy", "--binary=/usr/local/bin/app"}

    if _, runErr := dispatchGenerateCommand(newGenerateCommand(configuration, nil, defaultResolvedGenerator()), nil, arguments); false == errors.Is(runErr, ErrLogsDirectoryNotWritable) {
        t.Fatalf("expected the judgement to refuse the subdirectory the user cannot write, got %v", runErr)
    }

    generator, _ := resolveGeneratorConfig(GeneratorConfig{LogsDirectoryCheckDisabled: true})
    if _, runErr := dispatchGenerateCommand(newGenerateCommand(configuration, nil, generator), nil, arguments); nil != runErr {
        t.Fatalf("expected the door to skip the subdirectory judgement, got %v", runErr)
    }
}

func TestErrorDetailsOf_ReturnsOnACyclicChain(t *testing.T) {
    assertReturnsOnACyclicChain(t, func() {
        if details := errorDetailsOf(newCyclicChainError()); 0 != len(details) {
            t.Errorf("expected no details from a chain carrying no context, got: %v", details)
        }
    })
}

func TestRun_TheHeartbeatOptInWithoutALogsDirectoryIsRefused(t *testing.T) {
    tempDir := t.TempDir()
    commands := []clicontract.Command{newFakeCommandWithConfig("backup:run", EntryConfig{Schedule: &Schedule{Minute: "0", Hour: "2"}, LogDisabled: true})}

    _, runErr := runGenerateCommandWithConfiguration(
        t,
        commands,
        []string{"--out", filepath.Join(tempDir, "crontab"), "--binary", "/usr/local/bin/fakeapp", "--user", "apache"},
        newStubConfiguration(map[string]string{ParameterHeartbeatEnabled: "true"}),
    )
    if false == errors.Is(runErr, ErrHeartbeatPathUnresolved) || false == strings.Contains(runErr.Error(), ParameterHeartbeatEnabled) {
        t.Fatalf("expected the opt-in without a logs directory nor a heartbeat path refused naming the parameter, got %v", runErr)
    }

    if _, statErr := os.Stat(filepath.Join(tempDir, "crontab")); false == errors.Is(statErr, os.ErrNotExist) {
        t.Fatalf("expected nothing written, got %v", statErr)
    }
}

func TestRun_AHeartbeatDestinationWithoutAHeartbeatIsReportedIgnored(t *testing.T) {
    tempDir := t.TempDir()
    commands := []clicontract.Command{newFakeCommandWithConfig("backup:run", EntryConfig{Schedule: &Schedule{Minute: "0", Hour: "2"}, LogDisabled: true})}

    stdout, runErr := runGenerateCommandWithConfiguration(
        t,
        commands,
        []string{"--out", filepath.Join(tempDir, "crontab"), "--binary", "/usr/local/bin/fakeapp", "--user", "apache", "--heartbeat-destination", "default"},
        newStubConfiguration(nil),
    )
    if nil != runErr {
        t.Fatalf("run: %v", runErr)
    }

    if false == strings.Contains(stdout, "heartbeat destinations are set but no heartbeat is configured") {
        t.Fatalf("expected the ignored heartbeat destination reported, got %q", stdout)
    }
}

func dispatchGenerateCommandThroughItsRun(t *testing.T, generateCommand *GenerateCommand, configuration configcontract.Configuration, arguments []string) (string, error) {
    t.Helper()

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    if nil != configuration {
        serviceContainer.MustRegister(
            melodyconfig.ServiceConfig,
            func(resolver containercontract.Resolver) (configcontract.Configuration, error) {
                return configuration, nil
            },
            container.RegisterOptions{},
        )
    }

    var stdout bytes.Buffer
    runErr := melodycli.DispatchCommand(
        context.Background(),
        generateCommand,
        runtime.NewRun(context.Background(), serviceContainer.NewScope()),
        append([]string{generateCommand.Name()}, arguments...),
        &stdout,
        melodycli.DispatchOptions{},
    )

    return stdout.String(), runErr
}

func TestGenerateCommand_RunRefusesARuntimeWithoutAConfiguration(t *testing.T) {
    _, runErr := dispatchGenerateCommandThroughItsRun(t, newGenerateCommand(NewConfiguration(), nil, defaultResolvedGenerator()), nil, []string{"--out=" + filepath.Join(t.TempDir(), "app.crontab")})
    if nil == runErr || false == strings.Contains(runErr.Error(), "could not resolve the configuration service") {
        t.Fatalf("expected the missing configuration service named, got %v", runErr)
    }
}

func TestGenerateCommand_RunReportsNothingToWriteInTheJsonDocument(t *testing.T) {
    directory := t.TempDir()
    stdout, runErr := dispatchGenerateCommandThroughItsRun(t, newGenerateCommand(NewConfiguration(), nil, defaultResolvedGenerator()), newStubConfiguration(nil), []string{"--out=" + filepath.Join(directory, "app.crontab"), "--format=json"})
    if nil != runErr {
        t.Fatalf("run: %v", runErr)
    }

    if false == strings.Contains(stdout, NothingToWriteWarningCode) || false == strings.Contains(stdout, "nothing to write") {
        t.Fatalf("expected the json document to carry %s, got %q", NothingToWriteWarningCode, stdout)
    }
}

type refusingTemplate struct {
    refusedCommand string
}

func (instance *refusingTemplate) Name() string {
    return "refusing-cron"
}

func (instance *refusingTemplate) Render(entries []Entry, options RenderOptions) (string, error) {
    for _, entry := range entries {
        if instance.refusedCommand == entry.Name {
            return "", errors.New("the template refuses this destination")
        }
    }

    return "rendered\n", nil
}

func (instance *refusingTemplate) OwnershipMarker(applicationName string) string {
    return ""
}

func (instance *refusingTemplate) RendersUserColumn() bool {
    return true
}

func TestRun_ADestinationRefusedAtRenderLeavesEveryDestinationAsItWas(t *testing.T) {
    tempDir := t.TempDir()
    firstDestination := filepath.Join(tempDir, "a.crontab")
    if writeErr := os.WriteFile(firstDestination, []byte("previous\n"), 0o644); nil != writeErr {
        t.Fatalf("write: %v", writeErr)
    }

    commands := []clicontract.Command{
        newFakeCommandWithConfig("a:job", EntryConfig{Schedule: &Schedule{Minute: "0"}, LogDisabled: true, DestinationFile: firstDestination}),
        newFakeCommandWithConfig("b:job", EntryConfig{Schedule: &Schedule{Minute: "0"}, LogDisabled: true, DestinationFile: filepath.Join(tempDir, "b.crontab")}),
    }

    _, runErr := runGenerateCommandWithRegistrar(
        t,
        commands,
        []string{"--out", filepath.Join(tempDir, "default.crontab"), "--binary", "/usr/local/bin/fakeapp", "--user", "deploy", "--template", "refusing-cron"},
        func(command *GenerateCommand) {
            command.installTemplate(&refusingTemplate{refusedCommand: "b:job"})
        },
    )
    if nil == runErr {
        t.Fatalf("expected the refused render to fail the run")
    }

    if body, _ := os.ReadFile(firstDestination); "previous\n" != string(body) {
        t.Fatalf("expected the earlier destination left as it was, got %q", string(body))
    }
}
