package cron

import (
    "encoding/json"
    "errors"
    "io/fs"
    "os"
    "path/filepath"
    "strings"
    "testing"
    "time"

    clicontract "github.com/precision-soft/melody/v4/cli/contract"
)

func TestRunPruneEmptiesADestinationThisRunNoLongerProduces(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")
    retiredPath := filepath.Join(tempDir, "reports.crontab")

    baseArgs := []string{
        "--out", outputPath,
        "--logs-directory", filepath.Join(tempDir, "logs"),
        "--binary", "/usr/local/bin/fakeapp",
        "--user", "deploy",
    }

    _, firstErr := runGenerateCommand(
        t,
        []clicontract.Command{
            newFakeCommandWithConfig("reports:daily", EntryConfig{
                Schedule:        &Schedule{Minute: "0", Hour: "3"},
                DestinationFile: "reports.crontab",
            }),
        },
        baseArgs,
    )
    if nil != firstErr {
        t.Fatalf("the first generation failed: %v", firstErr)
    }

    firstContent, firstReadErr := os.ReadFile(retiredPath)
    if nil != firstReadErr {
        t.Fatalf("the first generation wrote no %s: %v", retiredPath, firstReadErr)
    }

    if false == strings.Contains(string(firstContent), "reports:daily") {
        t.Fatalf("the first generation did not name the job: %s", firstContent)
    }

    stdout, secondErr := runGenerateCommand(
        t,
        []clicontract.Command{
            newFakeCommandWithConfig("reports:daily", EntryConfig{
                Schedule: &Schedule{Minute: "0", Hour: "3"},
            }),
        },
        append(append([]string{}, baseArgs...), "--prune"),
    )
    if nil != secondErr {
        t.Fatalf("the second generation failed: %v", secondErr)
    }

    stale, staleErr := os.ReadFile(retiredPath)
    if nil != staleErr {
        t.Fatalf("expected the pruned destination to survive as an empty manifest: %v", staleErr)
    }

    if true == strings.Contains(string(stale), "reports:daily") {
        t.Fatalf("expected the retired destination to stop naming the job, got: %s", stale)
    }

    if false == strings.Contains(string(stale), CrontabOwnershipMarker) {
        t.Fatalf("expected the pruned destination to keep its ownership marker, got: %s", stale)
    }

    current, currentErr := os.ReadFile(outputPath)
    if nil != currentErr {
        t.Fatalf("the second generation wrote no %s: %v", outputPath, currentErr)
    }

    if false == strings.Contains(string(current), "reports:daily") {
        t.Fatalf("expected the job to live at its new destination, got: %s", current)
    }

    if false == strings.Contains(stdout, "pruned "+retiredPath) {
        t.Fatalf("expected the sweep to be reported, got: %q", stdout)
    }
}

func TestRunPruneIsReportedInTheJsonEnvelope(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")
    retiredPath := filepath.Join(tempDir, "reports.crontab")

    baseArgs := []string{
        "--out", outputPath,
        "--logs-directory", filepath.Join(tempDir, "logs"),
        "--binary", "/usr/local/bin/fakeapp",
        "--user", "deploy",
    }

    if _, firstErr := runGenerateCommand(
        t,
        []clicontract.Command{
            newFakeCommandWithConfig("reports:daily", EntryConfig{
                Schedule:        &Schedule{Minute: "0", Hour: "3"},
                DestinationFile: "reports.crontab",
            }),
        },
        baseArgs,
    ); nil != firstErr {
        t.Fatalf("the first generation failed: %v", firstErr)
    }

    stdout, secondErr := runGenerateCommand(
        t,
        []clicontract.Command{
            newFakeCommandWithConfig("reports:daily", EntryConfig{
                Schedule: &Schedule{Minute: "0", Hour: "3"},
            }),
        },
        append(append([]string{}, baseArgs...), "--prune", "--format=json"),
    )
    if nil != secondErr {
        t.Fatalf("the second generation failed: %v", secondErr)
    }

    document := map[string]any{}
    if unmarshalErr := json.Unmarshal([]byte(stdout), &document); nil != unmarshalErr {
        t.Fatalf("the envelope did not parse: %v, got %q", unmarshalErr, stdout)
    }

    data, hasData := document["data"].(map[string]any)
    if false == hasData {
        t.Fatalf("expected a data object, got %q", stdout)
    }

    pruned, hasPruned := data["pruned"].([]any)
    if false == hasPruned {
        t.Fatalf("expected pruned to be a list on every run, got %q", stdout)
    }

    if 1 != len(pruned) || retiredPath != pruned[0] {
        t.Fatalf("expected the swept destination to be named, got %v", pruned)
    }
}

func TestRunPruneLeavesAFileItCannotProveItWrote(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")
    foreignPath := filepath.Join(tempDir, "operator.crontab")

    foreignContent := "# written by the operator\n*/5 * * * * root /usr/local/bin/backup\n"
    if writeErr := os.WriteFile(foreignPath, []byte(foreignContent), 0o644); nil != writeErr {
        t.Fatalf("unexpected write error: %v", writeErr)
    }

    if _, runErr := runGenerateCommand(
        t,
        []clicontract.Command{
            newFakeCommandWithConfig("reports:daily", EntryConfig{
                Schedule: &Schedule{Minute: "0", Hour: "3"},
            }),
        },
        []string{
            "--out", outputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
            "--prune",
        },
    ); nil != runErr {
        t.Fatalf("the generation failed: %v", runErr)
    }

    survived, readErr := os.ReadFile(foreignPath)
    if nil != readErr {
        t.Fatalf("expected the operator's file to survive: %v", readErr)
    }

    if foreignContent != string(survived) {
        t.Fatalf("expected the operator's file untouched, got: %s", survived)
    }
}

func TestRunPruneSweepsWhenTheConfigurationBecomesEmpty(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")

    baseArgs := []string{
        "--out", outputPath,
        "--logs-directory", filepath.Join(tempDir, "logs"),
        "--binary", "/usr/local/bin/fakeapp",
        "--user", "deploy",
    }

    if _, firstErr := runGenerateCommand(
        t,
        []clicontract.Command{
            newFakeCommandWithConfig("reports:daily", EntryConfig{
                Schedule: &Schedule{Minute: "0", Hour: "3"},
            }),
        },
        baseArgs,
    ); nil != firstErr {
        t.Fatalf("the first generation failed: %v", firstErr)
    }

    stdout, secondErr := runGenerateCommand(
        t,
        nil,
        append(append([]string{}, baseArgs...), "--prune"),
    )
    if nil != secondErr {
        t.Fatalf("an empty configuration must stay a success, got: %v", secondErr)
    }

    if false == strings.Contains(stdout, "nothing to write") {
        t.Fatalf("expected the empty run to keep its message, got: %q", stdout)
    }

    swept, sweptErr := os.ReadFile(outputPath)
    if nil != sweptErr {
        t.Fatalf("expected the previously written destination to survive as an empty manifest: %v", sweptErr)
    }

    if true == strings.Contains(string(swept), "reports:daily") {
        t.Fatalf("expected the emptied configuration to stop the job, got: %s", swept)
    }
}

func TestRunReportsAnEmptyPrunedListWhenNothingIsSwept(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")

    stdout, runErr := runGenerateCommand(
        t,
        []clicontract.Command{
            newFakeCommandWithConfig("reports:daily", EntryConfig{
                Schedule: &Schedule{Minute: "0", Hour: "3"},
            }),
        },
        []string{
            "--out", outputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
            "--format=json",
        },
    )
    if nil != runErr {
        t.Fatalf("the generation failed: %v", runErr)
    }

    document := map[string]any{}
    if unmarshalErr := json.Unmarshal([]byte(stdout), &document); nil != unmarshalErr {
        t.Fatalf("the envelope did not parse: %v, got %q", unmarshalErr, stdout)
    }

    data := document["data"].(map[string]any)

    pruned, hasPruned := data["pruned"].([]any)
    if false == hasPruned {
        t.Fatalf("expected pruned to be a list even when nothing was swept, got %q", stdout)
    }

    if 0 != len(pruned) {
        t.Fatalf("expected an empty sweep, got %v", pruned)
    }
}

func TestRunWithoutPruneLeavesAStaleDestinationUntouched(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")
    retiredPath := filepath.Join(tempDir, "reports.crontab")

    baseArgs := []string{
        "--out", outputPath,
        "--logs-directory", filepath.Join(tempDir, "logs"),
        "--binary", "/usr/local/bin/fakeapp",
        "--user", "deploy",
    }

    if _, firstErr := runGenerateCommand(
        t,
        []clicontract.Command{
            newFakeCommandWithConfig("reports:daily", EntryConfig{
                Schedule:        &Schedule{Minute: "0", Hour: "3"},
                DestinationFile: "reports.crontab",
            }),
        },
        baseArgs,
    ); nil != firstErr {
        t.Fatalf("the first generation failed: %v", firstErr)
    }

    if _, secondErr := runGenerateCommand(
        t,
        []clicontract.Command{
            newFakeCommandWithConfig("reports:daily", EntryConfig{
                Schedule: &Schedule{Minute: "0", Hour: "3"},
            }),
        },
        baseArgs,
    ); nil != secondErr {
        t.Fatalf("the second generation failed: %v", secondErr)
    }

    stale, staleErr := os.ReadFile(retiredPath)
    if nil != staleErr {
        t.Fatalf("expected the stale destination to be left alone: %v", staleErr)
    }

    if false == strings.Contains(string(stale), "reports:daily") {
        t.Fatalf("expected the stale destination untouched without --prune, got: %s", stale)
    }
}

func TestRunPruneSweepsAK8sManifestDirectory(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "cronjobs.yaml")
    retiredPath := filepath.Join(tempDir, "reports.yaml")

    baseArgs := []string{
        "--out", outputPath,
        "--template", "k8s",
        "--image", "registry.example/app:1",
    }

    if _, firstErr := runGenerateCommand(
        t,
        []clicontract.Command{
            newFakeCommandWithConfig("reports:daily", EntryConfig{
                Schedule:        &Schedule{Minute: "0", Hour: "3"},
                DestinationFile: "reports.yaml",
            }),
        },
        baseArgs,
    ); nil != firstErr {
        t.Fatalf("the first generation failed: %v", firstErr)
    }

    if _, secondErr := runGenerateCommand(
        t,
        []clicontract.Command{
            newFakeCommandWithConfig("reports:daily", EntryConfig{
                Schedule: &Schedule{Minute: "0", Hour: "3"},
            }),
        },
        append(append([]string{}, baseArgs...), "--prune"),
    ); nil != secondErr {
        t.Fatalf("the second generation failed: %v", secondErr)
    }

    stale, staleErr := os.ReadFile(retiredPath)
    if nil != staleErr {
        t.Fatalf("expected the pruned manifest to survive as an empty document: %v", staleErr)
    }

    if true == strings.Contains(string(stale), "reports-daily") {
        t.Fatalf("expected the retired manifest to stop naming the CronJob, got: %s", stale)
    }

    if false == strings.Contains(string(stale), CrontabOwnershipMarker) {
        t.Fatalf("expected the pruned manifest to keep its ownership marker, got: %s", stale)
    }

    current, currentErr := os.ReadFile(outputPath)
    if nil != currentErr {
        t.Fatalf("the second generation wrote no %s: %v", outputPath, currentErr)
    }

    if false == strings.Contains(string(current), "reports-daily") {
        t.Fatalf("expected the CronJob to live at its new destination, got: %s", current)
    }
}

func TestFileCarriesOwnershipMarker_MatchesOnlyAnExactLeadingLine(t *testing.T) {
    tempDir := t.TempDir()

    owned := filepath.Join(tempDir, "owned")
    if writeErr := os.WriteFile(owned, []byte("# GENERATED FILE\n# DO NOT EDIT LOCALLY\n"+CrontabOwnershipMarker+"\n0 3 * * * job\n"), 0o644); nil != writeErr {
        t.Fatalf("write owned: %v", writeErr)
    }

    quoting := filepath.Join(tempDir, "quoting")
    if writeErr := os.WriteFile(quoting, []byte("# deployment notes\n# files carrying `"+CrontabOwnershipMarker+"` are managed\n"), 0o644); nil != writeErr {
        t.Fatalf("write quoting: %v", writeErr)
    }

    late := filepath.Join(tempDir, "late")
    lateContent := strings.Repeat("# filler line\n", ownershipMarkerLineLimit) + CrontabOwnershipMarker + "\n"
    if writeErr := os.WriteFile(late, []byte(lateContent), 0o644); nil != writeErr {
        t.Fatalf("write late: %v", writeErr)
    }

    suffixed := filepath.Join(tempDir, "suffixed")
    if writeErr := os.WriteFile(suffixed, []byte(CrontabOwnershipMarker+" (ansible-cron)\n---\n"), 0o644); nil != writeErr {
        t.Fatalf("write suffixed: %v", writeErr)
    }

    if carries, checkErr := fileCarriesOwnershipMarker(owned, CrontabOwnershipMarker); nil != checkErr || false == carries {
        t.Fatalf("expected the generated header to prove ownership, got carries=%v err=%v", carries, checkErr)
    }

    if carries, checkErr := fileCarriesOwnershipMarker(quoting, CrontabOwnershipMarker); nil != checkErr || true == carries {
        t.Fatalf("expected the quoting file to stay the operator's, got carries=%v err=%v", carries, checkErr)
    }

    if carries, checkErr := fileCarriesOwnershipMarker(late, CrontabOwnershipMarker); nil != checkErr || true == carries {
        t.Fatalf("expected a marker past the leading lines to prove nothing, got carries=%v err=%v", carries, checkErr)
    }

    if carries, checkErr := fileCarriesOwnershipMarker(suffixed, CrontabOwnershipMarker); nil != checkErr || true == carries {
        t.Fatalf("expected the suffixed custom marker to stay the custom dialect's, got carries=%v err=%v", carries, checkErr)
    }

    if carries, checkErr := fileCarriesOwnershipMarker(suffixed, CrontabOwnershipMarker+" (ansible-cron)"); nil != checkErr || false == carries {
        t.Fatalf("expected the custom marker to prove its own files, got carries=%v err=%v", carries, checkErr)
    }
}

func TestGenerateCommand_PruneLeavesABystanderFileThatQuotesTheMarker(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")

    bystander := filepath.Join(tempDir, "README")
    bystanderContent := "# deployment notes\n# files carrying `" + CrontabOwnershipMarker + "` are managed by the generator\n"
    if writeErr := os.WriteFile(bystander, []byte(bystanderContent), 0o644); nil != writeErr {
        t.Fatalf("write bystander: %v", writeErr)
    }

    _, runErr := runGenerateCommand(
        t,
        []clicontract.Command{
            newFakeCommandWithConfig("reports:daily", EntryConfig{
                Schedule: &Schedule{Minute: "0", Hour: "3"},
            }),
        },
        []string{
            "--out", outputPath,
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
            "--prune",
        },
    )
    if nil != runErr {
        t.Fatalf("generation failed: %v", runErr)
    }

    surviving, readErr := os.ReadFile(bystander)
    if nil != readErr {
        t.Fatalf("read bystander: %v", readErr)
    }

    if bystanderContent != string(surviving) {
        t.Fatalf("expected the quoting bystander to survive the sweep byte-identical, got: %s", surviving)
    }
}

func ownershipLineDialects() []struct {
    name  string
    extra []string
} {
    return []struct {
        name  string
        extra []string
    }{
        {TemplateNameCrontab, nil},
        {TemplateNameCrontabNoUser, nil},
        {TemplateNameK8s, []string{"--image", "registry.example/app:1"}},
    }
}

func containsExactLeadingLine(content string, line string) bool {
    lines := strings.SplitN(content, "\n", ownershipMarkerLineLimit+1)
    if ownershipMarkerLineLimit < len(lines) {
        lines = lines[:ownershipMarkerLineLimit]
    }

    for _, candidate := range lines {
        if line == strings.TrimSpace(candidate) {
            return true
        }
    }

    return false
}

func ownershipLineArguments(tempDir string, dialect string, extra []string) []string {
    return append([]string{
        "--logs-directory", filepath.Join(tempDir, "logs"),
        "--binary", "/usr/local/bin/fakeapp",
        "--user", "deploy",
        "--template", dialect,
    }, extra...)
}

func TestRunWritesTheOwnershipLineWithTheApplicationsName(t *testing.T) {
    for _, dialect := range ownershipLineDialects() {
        tempDir := t.TempDir()
        outputPath := filepath.Join(tempDir, "crontab")

        _, runErr := runGenerateCommandWithConfiguration(
            t,
            []clicontract.Command{newFakeCommandWithConfig("reports:daily", EntryConfig{Schedule: &Schedule{Minute: "0", Hour: "3"}})},
            append(ownershipLineArguments(tempDir, dialect.name, dialect.extra), "--out", outputPath),
            newStubConfigurationNamed(nil, "billing"),
        )
        if nil != runErr {
            t.Fatalf("%s: the generation failed: %v", dialect.name, runErr)
        }

        content, readErr := os.ReadFile(outputPath)
        if nil != readErr {
            t.Fatalf("%s: the generation wrote no %s: %v", dialect.name, outputPath, readErr)
        }

        if false == containsExactLeadingLine(string(content), CrontabOwnershipMarker+" for billing") {
            t.Fatalf("%s: expected the destination to open with the application's ownership line, got: %s", dialect.name, content)
        }

        if true == containsExactLeadingLine(string(content), CrontabOwnershipMarker) {
            t.Fatalf("%s: expected the bare marker not to stand as a line of its own beside the application's, got: %s", dialect.name, content)
        }
    }
}

func TestRunPruneLeavesTheDestinationsOfAnotherApplication(t *testing.T) {
    for _, dialect := range ownershipLineDialects() {
        tempDir := t.TempDir()
        neighbourPath := filepath.Join(tempDir, "neighbour.crontab")

        _, neighbourErr := runGenerateCommandWithConfiguration(
            t,
            []clicontract.Command{newFakeCommandWithConfig("neighbour:job", EntryConfig{Schedule: &Schedule{Minute: "0", Hour: "3"}})},
            append(ownershipLineArguments(tempDir, dialect.name, dialect.extra), "--out", neighbourPath),
            newStubConfigurationNamed(nil, "neighbour"),
        )
        if nil != neighbourErr {
            t.Fatalf("%s: the neighbour's generation failed: %v", dialect.name, neighbourErr)
        }

        before, beforeErr := os.ReadFile(neighbourPath)
        if nil != beforeErr {
            t.Fatalf("%s: the neighbour wrote no %s: %v", dialect.name, neighbourPath, beforeErr)
        }

        stdout, runErr := runGenerateCommandWithConfiguration(
            t,
            []clicontract.Command{newFakeCommandWithConfig("billing:job", EntryConfig{Schedule: &Schedule{Minute: "5", Hour: "4"}})},
            append(ownershipLineArguments(tempDir, dialect.name, dialect.extra), "--out", filepath.Join(tempDir, "billing.crontab"), "--prune"),
            newStubConfigurationNamed(nil, "billing"),
        )
        if nil != runErr {
            t.Fatalf("%s: the sweeping generation failed: %v", dialect.name, runErr)
        }

        after, afterErr := os.ReadFile(neighbourPath)
        if nil != afterErr {
            t.Fatalf("%s: the neighbour's destination is gone: %v", dialect.name, afterErr)
        }

        if string(before) != string(after) {
            t.Fatalf("%s: expected the neighbour's destination to be left byte for byte, got:\n%s\nwas:\n%s", dialect.name, after, before)
        }

        if true == strings.Contains(stdout, "pruned ") {
            t.Fatalf("%s: expected nothing to be swept, got: %q", dialect.name, stdout)
        }
    }
}

func TestRunPruneLeavesADestinationWrittenBeforeTheLineNamedTheApplication(t *testing.T) {
    tempDir := t.TempDir()
    legacyPath := filepath.Join(tempDir, "legacy.crontab")
    legacyContent := "#############################################################################\n#\n# GENERATED FILE\n# DO NOT EDIT LOCALLY\n#\n" + CrontabOwnershipMarker + "\n#############################################################################\n0 3 * * * deploy /usr/local/bin/fakeapp legacy:job\n"
    if writeErr := os.WriteFile(legacyPath, []byte(legacyContent), 0o644); nil != writeErr {
        t.Fatalf("write legacy: %v", writeErr)
    }

    stdout, runErr := runGenerateCommandWithConfiguration(
        t,
        []clicontract.Command{newFakeCommandWithConfig("billing:job", EntryConfig{Schedule: &Schedule{Minute: "5", Hour: "4"}})},
        append(ownershipLineArguments(tempDir, TemplateNameCrontab, nil), "--out", filepath.Join(tempDir, "billing.crontab"), "--prune"),
        newStubConfigurationNamed(nil, "billing"),
    )
    if nil != runErr {
        t.Fatalf("the sweeping generation failed: %v", runErr)
    }

    after, afterErr := os.ReadFile(legacyPath)
    if nil != afterErr {
        t.Fatalf("the legacy destination is gone: %v", afterErr)
    }

    if legacyContent != string(after) {
        t.Fatalf("expected the destination written under the bare marker to be left byte for byte, got: %s", after)
    }

    if true == strings.Contains(stdout, "pruned ") {
        t.Fatalf("expected nothing to be swept, got: %q", stdout)
    }
}

func TestRunPruneEmptiesTheApplicationsOwnStaleDestinationDownToItsLine(t *testing.T) {
    for _, dialect := range ownershipLineDialects() {
        tempDir := t.TempDir()
        stalePath := filepath.Join(tempDir, "stale.crontab")

        _, firstErr := runGenerateCommandWithConfiguration(
            t,
            []clicontract.Command{newFakeCommandWithConfig("reports:daily", EntryConfig{Schedule: &Schedule{Minute: "0", Hour: "3"}})},
            append(ownershipLineArguments(tempDir, dialect.name, dialect.extra), "--out", stalePath),
            newStubConfigurationNamed(nil, "billing"),
        )
        if nil != firstErr {
            t.Fatalf("%s: the first generation failed: %v", dialect.name, firstErr)
        }

        stdout, secondErr := runGenerateCommandWithConfiguration(
            t,
            []clicontract.Command{newFakeCommandWithConfig("reports:daily", EntryConfig{Schedule: &Schedule{Minute: "0", Hour: "3"}})},
            append(ownershipLineArguments(tempDir, dialect.name, dialect.extra), "--out", filepath.Join(tempDir, "current.crontab"), "--prune"),
            newStubConfigurationNamed(nil, "billing"),
        )
        if nil != secondErr {
            t.Fatalf("%s: the second generation failed: %v", dialect.name, secondErr)
        }

        stale, staleErr := os.ReadFile(stalePath)
        if nil != staleErr {
            t.Fatalf("%s: expected the pruned destination to survive as an empty manifest: %v", dialect.name, staleErr)
        }

        if true == strings.Contains(string(stale), "reports:daily") {
            t.Fatalf("%s: expected the retired destination to stop naming the job, got: %s", dialect.name, stale)
        }

        if false == containsExactLeadingLine(string(stale), CrontabOwnershipMarker+" for billing") {
            t.Fatalf("%s: expected the emptied destination to keep the application's ownership line, got: %s", dialect.name, stale)
        }

        if false == strings.Contains(stdout, "pruned "+stalePath) {
            t.Fatalf("%s: expected the sweep to be reported, got: %q", dialect.name, stdout)
        }
    }
}

func TestRunPruneIsRefusedWhenTheApplicationHasNoName(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")
    stalePath := filepath.Join(tempDir, "stale.crontab")
    staleContent := "#\n" + CrontabOwnershipMarker + "\n0 3 * * * deploy /usr/local/bin/fakeapp stale:job\n"
    if writeErr := os.WriteFile(stalePath, []byte(staleContent), 0o644); nil != writeErr {
        t.Fatalf("write stale: %v", writeErr)
    }

    _, runErr := runGenerateCommandWithConfiguration(
        t,
        []clicontract.Command{newFakeCommandWithConfig("reports:daily", EntryConfig{Schedule: &Schedule{Minute: "0", Hour: "3"}})},
        append(ownershipLineArguments(tempDir, TemplateNameCrontab, nil), "--out", outputPath, "--prune"),
        newStubConfigurationNamed(nil, ""),
    )
    if nil == runErr || false == strings.Contains(runErr.Error(), "the cli configuration carries none") {
        t.Fatalf("expected the sweep to be refused for want of an application name, got: %v", runErr)
    }

    content, readErr := os.ReadFile(outputPath)
    if nil != readErr {
        t.Fatalf("expected the destination to be written before the sweep was refused: %v", readErr)
    }

    if false == containsExactLeadingLine(string(content), CrontabOwnershipMarker) {
        t.Fatalf("expected a nameless run to write the bare marker, got: %s", content)
    }

    after, afterErr := os.ReadFile(stalePath)
    if nil != afterErr || staleContent != string(after) {
        t.Fatalf("expected the refused sweep to touch nothing, got err=%v content=%s", afterErr, after)
    }
}

func TestRunRefusesAnApplicationNameThatSpansLines(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")

    _, runErr := runGenerateCommandWithConfiguration(
        t,
        []clicontract.Command{newFakeCommandWithConfig("reports:daily", EntryConfig{Schedule: &Schedule{Minute: "0", Hour: "3"}})},
        append(ownershipLineArguments(tempDir, TemplateNameCrontab, nil), "--out", outputPath),
        newStubConfigurationNamed(nil, "billing\n0 * * * * root /bin/sh"),
    )
    if false == errors.Is(runErr, ErrInvalidApplicationName) {
        t.Fatalf("expected a name spanning lines to be refused before anything is written, got: %v", runErr)
    }

    if _, statErr := os.Stat(outputPath); nil == statErr {
        t.Fatalf("expected nothing to be written under a refused name")
    }
}

func TestRunRefusesAnApplicationNameCarryingAControlCharacter(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")

    _, runErr := runGenerateCommandWithConfiguration(
        t,
        []clicontract.Command{newFakeCommandWithConfig("reports:daily", EntryConfig{Schedule: &Schedule{Minute: "0", Hour: "3"}})},
        append(ownershipLineArguments(tempDir, TemplateNameCrontab, nil), "--out", outputPath),
        newStubConfigurationNamed(nil, "billing\x1b[2K"),
    )
    if false == errors.Is(runErr, ErrInvalidApplicationName) {
        t.Fatalf("expected a name carrying a control character to be refused, got: %v", runErr)
    }

    if _, statErr := os.Stat(outputPath); nil == statErr {
        t.Fatalf("expected nothing to be written under a refused name")
    }
}

func TestFileCarriesOwnershipMarker_KeepsOneApplicationsLineApartFromAnothersAndFromTheBarePrefix(t *testing.T) {
    tempDir := t.TempDir()

    files := map[string]string{
        "billing":   CrontabOwnershipMarker + " for billing",
        "neighbour": CrontabOwnershipMarker + " for neighbour",
        "bare":      CrontabOwnershipMarker,
    }
    for name, line := range files {
        if writeErr := os.WriteFile(filepath.Join(tempDir, name), []byte("# GENERATED FILE\n"+line+"\n0 3 * * * job\n"), 0o644); nil != writeErr {
            t.Fatalf("write %s: %v", name, writeErr)
        }
    }

    for name, expected := range map[string]bool{"billing": true, "neighbour": false, "bare": false} {
        carries, checkErr := fileCarriesOwnershipMarker(filepath.Join(tempDir, name), CrontabOwnershipMarker+" for billing")
        if nil != checkErr || expected != carries {
            t.Fatalf("expected the %s file to answer carries=%v for billing's line, got carries=%v err=%v", name, expected, carries, checkErr)
        }
    }
}

type decoratingCrontabTemplate struct {
    *CrontabTemplate
}

func (instance *decoratingCrontabTemplate) Render(entries []Entry, options RenderOptions) (string, error) {
    rendered, renderErr := instance.CrontabTemplate.Render(entries, options)

    return "# decorated by the application\n" + rendered, renderErr
}

type bareMarkerCrontabTemplate struct {
    *CrontabTemplate
}

func (instance *bareMarkerCrontabTemplate) OwnershipMarker(applicationName string) string {
    return CrontabOwnershipMarker
}

func (instance *bareMarkerCrontabTemplate) Render(entries []Entry, options RenderOptions) (string, error) {
    options.ApplicationName = ""

    rendered, renderErr := instance.CrontabTemplate.Render(entries, options)

    return "# decorated by the application\n" + rendered, renderErr
}

func TestRunPruneIsRefusedOnADialectWhoseLineDoesNotNameTheApplication(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")
    legacyPath := filepath.Join(tempDir, "legacy.crontab")
    legacyContent := "#\n" + CrontabOwnershipMarker + "\n0 3 * * * deploy /usr/local/bin/old legacy:job\n"
    if writeErr := os.WriteFile(legacyPath, []byte(legacyContent), 0o644); nil != writeErr {
        t.Fatalf("write legacy: %v", writeErr)
    }

    var builtin *CrontabTemplate
    for _, template := range BuiltinTemplates() {
        if candidate, isCrontab := template.(*CrontabTemplate); true == isCrontab && "crontab" == candidate.Name() {
            builtin = candidate
        }
    }
    if nil == builtin {
        t.Fatalf("expected the builtin crontab dialect among the builtins")
    }

    generateCommand := newGenerateCommandForTest(buildConfigurationFromFakeCommands([]clicontract.Command{newFakeCommandWithConfig("reports:daily", EntryConfig{Schedule: &Schedule{Minute: "0", Hour: "3"}})}))
    generateCommand.installTemplate(&bareMarkerCrontabTemplate{CrontabTemplate: builtin})

    _, runErr := dispatchGenerateCommand(
        generateCommand,
        newStubConfigurationNamed(nil, "billing"),
        append(ownershipLineArguments(tempDir, "crontab", nil), "--out", outputPath, "--prune"),
    )
    if nil == runErr || false == strings.Contains(runErr.Error(), "the template's line does not") {
        t.Fatalf("expected the sweep refused on a line that does not name the application, got: %v", runErr)
    }

    content, readErr := os.ReadFile(outputPath)
    if nil != readErr || false == strings.Contains(string(content), "# decorated by the application") {
        t.Fatalf("expected the wrapper's destination written before the sweep was refused, got %q (%v)", content, readErr)
    }

    after, afterErr := os.ReadFile(legacyPath)
    if nil != afterErr || legacyContent != string(after) {
        t.Fatalf("expected the bare-marker neighbour left byte for byte, got %q (%v)", after, afterErr)
    }
}

func TestRunADialectEmbeddingABuiltinCarriesTheApplicationsLineAndItsPruneSweeps(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")
    stalePath := filepath.Join(tempDir, "stale.crontab")
    staleContent := "#\n" + CrontabOwnershipMarker + " for billing\n0 3 * * * deploy /usr/local/bin/old stale:job\n"
    if writeErr := os.WriteFile(stalePath, []byte(staleContent), 0o644); nil != writeErr {
        t.Fatalf("write stale: %v", writeErr)
    }

    var builtin *CrontabTemplate
    for _, template := range BuiltinTemplates() {
        if candidate, isCrontab := template.(*CrontabTemplate); true == isCrontab && "crontab" == candidate.Name() {
            builtin = candidate
        }
    }
    if nil == builtin {
        t.Fatalf("expected the builtin crontab dialect among the builtins")
    }

    generateCommand := newGenerateCommand(buildConfigurationFromFakeCommands([]clicontract.Command{newFakeCommandWithConfig("reports:daily", EntryConfig{Schedule: &Schedule{Minute: "0", Hour: "3"}})}), []Template{&decoratingCrontabTemplate{CrontabTemplate: builtin}}, defaultResolvedGenerator())

    _, runErr := dispatchGenerateCommand(
        generateCommand,
        newStubConfigurationNamed(nil, "billing"),
        append(ownershipLineArguments(tempDir, "crontab", nil), "--out", outputPath, "--prune"),
    )
    if nil != runErr {
        t.Fatalf("the generation failed: %v", runErr)
    }

    content, readErr := os.ReadFile(outputPath)
    if nil != readErr {
        t.Fatalf("the generation wrote no %s: %v", outputPath, readErr)
    }

    if false == strings.Contains(string(content), "# decorated by the application") || false == containsExactLeadingLine(string(content), CrontabOwnershipMarker+" for billing") {
        t.Fatalf("expected the wrapper's own rendering carrying the application's line, got: %s", content)
    }

    stale, staleErr := os.ReadFile(stalePath)
    if nil != staleErr || true == strings.Contains(string(stale), "stale:job") {
        t.Fatalf("expected the stale destination emptied by the sweep, got %q (%v)", stale, staleErr)
    }
}

func TestFileCarriesOwnershipMarker_ReadsTheMarkerLineTrimmedUpToTheTenthLine(t *testing.T) {
    tempDir := t.TempDir()

    carriageReturn := filepath.Join(tempDir, "crlf")
    if writeErr := os.WriteFile(carriageReturn, []byte("# GENERATED FILE\r\n"+CrontabOwnershipMarker+"  \r\n0 3 * * * job\r\n"), 0o644); nil != writeErr {
        t.Fatalf("write crlf: %v", writeErr)
    }

    if carries, checkErr := fileCarriesOwnershipMarker(carriageReturn, CrontabOwnershipMarker); nil != checkErr || false == carries {
        t.Fatalf("expected a CRLF destination to carry the marker, got %v, %v", carries, checkErr)
    }

    tenth := filepath.Join(tempDir, "tenth")
    if writeErr := os.WriteFile(tenth, []byte(strings.Repeat("# filler line\n", ownershipMarkerLineLimit-1)+CrontabOwnershipMarker), 0o644); nil != writeErr {
        t.Fatalf("write tenth: %v", writeErr)
    }

    if carries, checkErr := fileCarriesOwnershipMarker(tenth, CrontabOwnershipMarker); nil != checkErr || false == carries {
        t.Fatalf("expected the marker on the tenth line, the last without a newline, to count, got %v, %v", carries, checkErr)
    }
}

func TestRunPruneLeavesAYoungTemporaryFileAloneAndRemovesAnAgedOne(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")

    args := []string{
        "--out", outputPath,
        "--logs-directory", filepath.Join(tempDir, "logs"),
        "--binary", "/usr/local/bin/fakeapp",
        "--user", "deploy",
    }

    commands := []clicontract.Command{
        newFakeCommandWithConfig("reports:daily", EntryConfig{Schedule: &Schedule{Minute: "0", Hour: "3"}}),
    }

    if _, firstErr := runGenerateCommand(t, commands, args); nil != firstErr {
        t.Fatalf("the first generation failed: %v", firstErr)
    }

    generated, readErr := os.ReadFile(outputPath)
    if nil != readErr {
        t.Fatalf("read: %v", readErr)
    }

    youngPath := filepath.Join(tempDir, ".melody-cron-young.tmp")
    agedPath := filepath.Join(tempDir, ".melody-cron-aged.tmp")

    for _, path := range []string{youngPath, agedPath} {
        if writeErr := os.WriteFile(path, generated, 0o644); nil != writeErr {
            t.Fatalf("write %s: %v", path, writeErr)
        }
    }

    aged := time.Now().Add(-10 * time.Minute)
    if chtimesErr := os.Chtimes(agedPath, aged, aged); nil != chtimesErr {
        t.Fatalf("chtimes: %v", chtimesErr)
    }

    if _, secondErr := runGenerateCommand(t, commands, append(append([]string{}, args...), "--prune")); nil != secondErr {
        t.Fatalf("the pruning generation failed: %v", secondErr)
    }

    young, _ := os.ReadFile(youngPath)
    if false == strings.Contains(string(young), "reports:daily") {
        t.Fatalf("expected a young temporary file, which a run in flight may own, left untouched, got: %s", young)
    }

    if _, statErr := os.Stat(agedPath); false == errors.Is(statErr, os.ErrNotExist) {
        t.Fatalf("expected an aged temporary file removed as a leftover, got %v", statErr)
    }
}

func TestRunPruneRemovesAnAgedTemporaryFileNamingNoApplicationAndKeepsAnotherApplications(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")

    args := []string{
        "--out", outputPath,
        "--logs-directory", filepath.Join(tempDir, "logs"),
        "--binary", "/usr/local/bin/fakeapp",
        "--user", "deploy",
    }

    commands := []clicontract.Command{
        newFakeCommandWithConfig("reports:daily", EntryConfig{Schedule: &Schedule{Minute: "0", Hour: "3"}}),
    }

    if _, firstErr := runGenerateCommand(t, commands, args); nil != firstErr {
        t.Fatalf("the first generation failed: %v", firstErr)
    }

    emptyPath := filepath.Join(tempDir, ".melody-cron-empty.tmp")
    foreignPath := filepath.Join(tempDir, ".melody-cron-foreign.tmp")
    aged := time.Now().Add(-10 * time.Minute)

    for path, content := range map[string]string{emptyPath: "", foreignPath: ownershipMarkerLine("billing") + "\n# partial"} {
        if writeErr := os.WriteFile(path, []byte(content), 0o644); nil != writeErr {
            t.Fatalf("write %s: %v", path, writeErr)
        }

        if chtimesErr := os.Chtimes(path, aged, aged); nil != chtimesErr {
            t.Fatalf("chtimes: %v", chtimesErr)
        }
    }

    if _, secondErr := runGenerateCommand(t, commands, append(append([]string{}, args...), "--prune")); nil != secondErr {
        t.Fatalf("the pruning generation failed: %v", secondErr)
    }

    if _, statErr := os.Stat(emptyPath); false == errors.Is(statErr, os.ErrNotExist) {
        t.Fatalf("expected an aged empty temporary file removed, got %v", statErr)
    }

    if _, statErr := os.Stat(foreignPath); nil != statErr {
        t.Fatalf("expected another application's temporary file kept, got %v", statErr)
    }
}

func TestRunPruneOverAnOutputDirectoryThatIsNotThereSucceeds(t *testing.T) {
    tempDir := t.TempDir()

    _, runErr := runGenerateCommand(
        t,
        []clicontract.Command{
            newFakeCommandWithConfig("reports:daily", EntryConfig{Schedule: &Schedule{Minute: "0", Hour: "3"}, DestinationFile: filepath.Join(tempDir, "elsewhere", "reports.crontab")}),
        },
        []string{
            "--out", filepath.Join(tempDir, "missing", "crontab"),
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "deploy",
            "--prune",
        },
    )
    if nil != runErr {
        t.Fatalf("expected a prune over an output directory no destination created to find nothing to sweep, got %v", runErr)
    }

    if _, statErr := os.Stat(filepath.Join(tempDir, "elsewhere", "reports.crontab")); nil != statErr {
        t.Fatalf("expected the absolute destination written, got %v", statErr)
    }
}

func TestRunPruneLeavesADestinationItEmptiedBeforeAndReportsNothing(t *testing.T) {
    tempDir := t.TempDir()
    outputPath := filepath.Join(tempDir, "crontab")
    retiredPath := filepath.Join(tempDir, "reports.crontab")

    args := []string{
        "--out", outputPath,
        "--logs-directory", filepath.Join(tempDir, "logs"),
        "--binary", "/usr/local/bin/fakeapp",
        "--user", "deploy",
    }

    if _, firstErr := runGenerateCommand(t, []clicontract.Command{newFakeCommandWithConfig("reports:daily", EntryConfig{Schedule: &Schedule{Minute: "0", Hour: "3"}, DestinationFile: "reports.crontab"})}, args); nil != firstErr {
        t.Fatalf("the first generation failed: %v", firstErr)
    }

    moved := []clicontract.Command{newFakeCommandWithConfig("reports:daily", EntryConfig{Schedule: &Schedule{Minute: "0", Hour: "3"}})}
    pruneArgs := append(append([]string{}, args...), "--prune")

    firstPrune, firstPruneErr := runGenerateCommand(t, moved, pruneArgs)
    if nil != firstPruneErr || false == strings.Contains(firstPrune, "pruned "+retiredPath) {
        t.Fatalf("expected the first prune to empty the retired destination, got %q %v", firstPrune, firstPruneErr)
    }

    emptied, _ := os.Stat(retiredPath)

    secondPrune, secondPruneErr := runGenerateCommand(t, moved, pruneArgs)
    if nil != secondPruneErr || true == strings.Contains(secondPrune, "pruned") {
        t.Fatalf("expected a destination emptied before to be left and not reported, got %q %v", secondPrune, secondPruneErr)
    }

    if again, _ := os.Stat(retiredPath); false == again.ModTime().Equal(emptied.ModTime()) {
        t.Fatalf("expected the emptied destination not rewritten")
    }
}

func TestRunPruneOverAnOutputPathUnderARegularFileIsRefused(t *testing.T) {
    tempDir := t.TempDir()
    blocker := filepath.Join(tempDir, "blocker")

    if writeErr := os.WriteFile(blocker, []byte("x"), 0o644); nil != writeErr {
        t.Fatalf("setup: %v", writeErr)
    }

    _, pruneErr := pruneStaleDestinations(&runOptions{template: defaultCrontabTemplate, outputPath: filepath.Join(blocker, "crontab"), prune: true, applicationName: "app"}, nil)
    if nil == pruneErr || false == strings.Contains(pruneErr.Error(), "could not read the output directory to prune it") {
        t.Fatalf("expected a directory that cannot be read, short of missing, refused, got %v", pruneErr)
    }
}

func TestRunPruneLeavesADestinationThisRunWroteUnderAnotherSpelling(t *testing.T) {
    realDirectory := t.TempDir()
    linkDirectory := filepath.Join(t.TempDir(), "link")
    if linkErr := os.Symlink(realDirectory, linkDirectory); nil != linkErr {
        t.Skipf("symlinks unavailable: %v", linkErr)
    }

    destinationPath := filepath.Join(realDirectory, "reports.crontab")
    commands := []clicontract.Command{
        newFakeCommandWithConfig("reports:daily", EntryConfig{
            Schedule:        &Schedule{Minute: "0", Hour: "3"},
            DestinationFile: destinationPath,
        }),
    }
    arguments := []string{
        "--out", filepath.Join(linkDirectory, "crontab"),
        "--logs-directory", filepath.Join(realDirectory, "logs"),
        "--binary", "/usr/local/bin/fakeapp",
        "--user", "deploy",
        "--prune",
    }

    for run := 1; run <= 2; run++ {
        if _, runErr := runGenerateCommand(t, commands, arguments); nil != runErr {
            t.Fatalf("generation %d failed: %v", run, runErr)
        }
    }

    content, readErr := os.ReadFile(destinationPath)
    if nil != readErr || false == strings.Contains(string(content), "reports:daily") {
        t.Fatalf("expected the destination the run wrote kept, got %q %v", content, readErr)
    }
}

func TestRunPruneGoesOnPastACandidateItMayNotOpen(t *testing.T) {
    tempDir := t.TempDir()
    blockedPath := filepath.Join(tempDir, "blocked.crontab")
    if writeErr := os.WriteFile(blockedPath, []byte("# not ours\n"), 0o644); nil != writeErr {
        t.Fatalf("write: %v", writeErr)
    }

    previousOpen := openPruneCandidate
    t.Cleanup(func() { openPruneCandidate = previousOpen })
    openPruneCandidate = func(path string) (*os.File, error) {
        if blockedPath == path {
            return nil, &fs.PathError{Op: "open", Path: path, Err: fs.ErrPermission}
        }

        return previousOpen(path)
    }

    owned, ownershipErr := fileCarriesOwnershipMarker(blockedPath, "# marker")
    if nil != ownershipErr || true == owned {
        t.Fatalf("expected a candidate it may not open read as another's, got %v %v", owned, ownershipErr)
    }
}
