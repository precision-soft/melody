package wiring

import (
    "bytes"
    "context"
    "errors"
    "io"
    "os"
    "path/filepath"
    "slices"
    "strings"
    "testing"

    melodycli "github.com/precision-soft/melody/v4/cli"
    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/config"
    configcontract "github.com/precision-soft/melody/v4/config/contract"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

const (
    commandFixtureImportPath       = "example.com/generated/app"
    commandFixtureBrokenImportPath = "example.com/generated/broken"
)

type emptyEnvironmentSource struct {
}

func (instance *emptyEnvironmentSource) Load(ctx context.Context) (map[string]string, error) {
    return map[string]string{}, nil
}

func writeCommandFixtureFile(t *testing.T, projectDirectory string, relativePath string, content string) {
    t.Helper()

    fullPath := filepath.Join(projectDirectory, relativePath)
    if mkdirErr := os.MkdirAll(filepath.Dir(fullPath), 0o755); nil != mkdirErr {
        t.Fatalf("mkdir: %v", mkdirErr)
    }

    if writeErr := os.WriteFile(fullPath, []byte(content), 0o644); nil != writeErr {
        t.Fatalf("write: %v", writeErr)
    }
}

func newCommandFixtureProject(t *testing.T) string {
    t.Helper()

    projectDirectory := t.TempDir()

    writeCommandFixtureFile(
        t,
        projectDirectory,
        "app/service.go",
        "package app\n\ntype Thing struct{}\n\nfunc NewThing() *Thing {\n    return &Thing{}\n}\n",
    )

    writeCommandFixtureFile(
        t,
        projectDirectory,
        "app/postgres.go",
        "//go:build with_postgres\n\npackage app\n\ntype Postgres struct{}\n\nfunc NewPostgres() *Postgres {\n    return &Postgres{}\n}\n",
    )

    writeCommandFixtureFile(
        t,
        projectDirectory,
        "app/vendor/dependency/dependency.go",
        "package dependency\n\ntype Vendored struct{}\n\nfunc NewVendored() *Vendored {\n    return &Vendored{}\n}\n",
    )

    writeCommandFixtureFile(
        t,
        projectDirectory,
        "broken/broken.go",
        "package broken\n\ntype Broken struct{}\n\nfunc NewBroken() (*Broken, string, error) {\n    return &Broken{}, \"\", nil\n}\n",
    )

    return projectDirectory
}

type commandFixtureRuntime struct {
    containercontract.Runtime
    serviceContainer containercontract.Container
}

func newCommandFixtureRuntime(t *testing.T, projectDirectory string) *commandFixtureRuntime {
    t.Helper()

    environment, environmentErr := config.NewEnvironment(context.Background(), &emptyEnvironmentSource{})
    if nil != environmentErr {
        t.Fatalf("new environment: %v", environmentErr)
    }

    configuration, configurationErr := config.NewConfiguration(environment, projectDirectory, config.ConfigurationConfig{})
    if nil != configurationErr {
        t.Fatalf("new configuration: %v", configurationErr)
    }

    serviceContainer := container.NewContainer(container.ContainerConfig{})

    container.MustRegister[configcontract.Configuration](
        serviceContainer,
        config.ServiceConfig,
        func(resolver containercontract.Resolver) (configcontract.Configuration, error) {
            return configuration, nil
        },
        container.RegisterOptions{},
    )

    return &commandFixtureRuntime{
        Runtime:          runtime.NewRun(context.Background(), serviceContainer.NewScope()),
        serviceContainer: serviceContainer,
    }
}

func runGenerateCommand(
    t *testing.T,
    projectDirectory string,
    bindSet *BindSet,
    config GenerateConfig,
    arguments ...string,
) (string, error) {
    t.Helper()

    command := NewGenerateCommand(bindSet, config)
    runtimeInstance := newCommandFixtureRuntime(t, projectDirectory)

    output := &bytes.Buffer{}

    outPath := ""
    if false == slices.Contains(arguments, "--out") {
        outPath = filepath.Join(t.TempDir(), "wiring_gen.go")
        arguments = append(arguments, "--out", outPath)
    }

    runErr := melodycli.DispatchCommand(
        context.Background(),
        command,
        runtimeInstance,
        append([]string{command.Name()}, arguments...),
        output,
        melodycli.DispatchOptions{},
    )

    written := output.String()
    if "" != outPath {
        source, readErr := os.ReadFile(outPath)
        if nil == readErr {
            written = written + string(source)
        }
    }

    return written, runErr
}

func appBindSet() *BindSet {
    bindSet := NewBindSet()
    bindSet.Package(commandFixtureImportPath, "app")

    return bindSet
}

func TestGenerateCommand_WithoutTheTagTheGatedConstructorIsAbsentAndItsFileIsNamedExcluded(t *testing.T) {
    projectDirectory := newCommandFixtureProject(t)

    output, runErr := runGenerateCommand(t, projectDirectory, appBindSet(), GenerateConfig{}, "--report-excluded")
    if nil != runErr {
        t.Fatalf("expected the generation to succeed, got %v", runErr)
    }

    if false == strings.Contains(output, "NewThing") {
        t.Fatalf("expected the untagged constructor in the generated source, got:\n%s", output)
    }

    if true == strings.Contains(output, "NewPostgres") {
        t.Fatalf("expected the tagged constructor to stay out of the generated source, got:\n%s", output)
    }

    if false == strings.Contains(output, "registered 1 constructors") {
        t.Fatalf("expected the report to name the constructor count, got:\n%s", output)
    }

    if false == strings.Contains(output, "excluded by build constraints") ||
        false == strings.Contains(output, filepath.Join("app", "postgres.go")) {
        t.Fatalf("expected the build-excluded file named on request, got:\n%s", output)
    }
}

func TestGenerateCommand_ThreadsTheConfiguredTagsIntoTheScan(t *testing.T) {
    projectDirectory := newCommandFixtureProject(t)

    output, runErr := runGenerateCommand(
        t,
        projectDirectory,
        appBindSet(),
        GenerateConfig{BuildTags: []string{"with_postgres"}},
        "--report-excluded",
    )
    if nil != runErr {
        t.Fatalf("expected the generation to succeed, got %v", runErr)
    }

    if false == strings.Contains(output, "NewPostgres") {
        t.Fatalf("expected the tagged constructor in the generated source once its tag is passed, got:\n%s", output)
    }

    if false == strings.Contains(output, "registered 2 constructors") {
        t.Fatalf("expected both constructors registered, got:\n%s", output)
    }

    if true == strings.Contains(output, "excluded by build constraints") {
        t.Fatalf("expected nothing reported as excluded once the tag is passed, got:\n%s", output)
    }
}

func TestGenerateCommand_RejectsAConstraintExpressionInTheConfiguredTags(t *testing.T) {
    projectDirectory := newCommandFixtureProject(t)

    _, runErr := runGenerateCommand(t, projectDirectory, appBindSet(), GenerateConfig{BuildTags: []string{"!with_postgres"}})
    if nil == runErr {
        t.Fatalf("expected a constraint expression to fail the command")
    }

    if false == strings.Contains(runErr.Error(), "plain tag identifier") {
        t.Fatalf("unexpected error %v", runErr)
    }
}

func TestGenerateCommand_StrictFailsOnASkippedConstructor(t *testing.T) {
    projectDirectory := newCommandFixtureProject(t)

    brokenBindSet := NewBindSet()
    brokenBindSet.Package(commandFixtureBrokenImportPath, "broken")

    output, runErr := runGenerateCommand(t, projectDirectory, brokenBindSet, GenerateConfig{})
    if nil != runErr {
        t.Fatalf("expected a skipped constructor to stay non-fatal without strict, got %v", runErr)
    }

    if false == strings.Contains(output, "skipped NewBroken") {
        t.Fatalf("expected the skipped constructor named in the report, got:\n%s", output)
    }

    brokenBindSet = NewBindSet()
    brokenBindSet.Package(commandFixtureBrokenImportPath, "broken")

    _, strictErr := runGenerateCommand(t, projectDirectory, brokenBindSet, GenerateConfig{}, "--strict")
    if nil == strictErr {
        t.Fatalf("expected strict to fail on a skipped constructor")
    }

    if false == strings.Contains(strictErr.Error(), "constructors were skipped") {
        t.Fatalf("unexpected strict error %v", strictErr)
    }
}

func TestGenerateCommand_TheStdoutSourceIsNotWrappedInTheBanner(t *testing.T) {
    written := runRegisteredGenerateCommand(t, nil)

    if false == strings.HasPrefix(written, "// Code generated by melody:wiring:generate. DO NOT EDIT.") {
        t.Fatalf("expected the generated source alone on stdout, got %q", written[:min(len(written), 80)])
    }
    if true == strings.Contains(written, "[melody:wiring:generate] [finished]") {
        t.Fatalf("expected no finish banner after the source, got %q", written)
    }

    written = runRegisteredGenerateCommand(t, []string{"--quiet=false"})

    if false == strings.Contains(written, "[melody:wiring:generate] [started]") {
        t.Fatalf("expected the banner back under --quiet=false, got %q", written[:min(len(written), 80)])
    }

    written = runRegisteredGenerateCommand(t, []string{"--quiet=false", "--no-color"})

    if false == strings.Contains(written, "[melody:wiring:generate] [started]") || true == strings.Contains(written, "\x1b[") {
        t.Fatalf("expected an uncoloured frame under --quiet=false --no-color, got %q", written[:min(len(written), 80)])
    }
}

func runRegisteredGenerateCommand(t *testing.T, arguments []string) string {
    t.Helper()

    projectDirectory := newCommandFixtureProject(t)
    command := NewGenerateCommand(appBindSet(), GenerateConfig{})
    runtimeInstance := newCommandFixtureRuntime(t, projectDirectory)

    buffer := &bytes.Buffer{}
    rootCommand := melodycli.NewRoot("app", "desc", melodycli.RootConfig{Writer: buffer, ErrorWriter: buffer})

    rootCommand.Register(command, runtimeInstance)

    runErr := rootCommand.Run(context.Background(), append([]string{"app", command.Name()}, arguments...))
    if nil != runErr {
        t.Fatalf("expected no error, got %v", runErr)
    }

    return buffer.String()
}

func TestGenerateCommand_WritesTheGeneratedSourceToTheOutPath(t *testing.T) {
    projectDirectory := newCommandFixtureProject(t)

    output, runErr := runGenerateCommand(
        t,
        projectDirectory,
        appBindSet(),
        GenerateConfig{PackageName: "generated", FunctionName: "RegisterAppServices"},
        "--out",
        filepath.Join("internal", "generated", "wiring_gen.go"),
    )
    if nil != runErr {
        t.Fatalf("expected the generation to succeed, got %v", runErr)
    }

    outputPath := filepath.Join(projectDirectory, "internal", "generated", "wiring_gen.go")

    written, readErr := os.ReadFile(outputPath)
    if nil != readErr {
        t.Fatalf("expected the generated wiring written to the out path: %v", readErr)
    }

    writtenSource := string(written)

    if false == strings.Contains(writtenSource, generatedFileNote) {
        t.Fatalf("expected the generated file note in the written file, got:\n%s", writtenSource)
    }

    if false == strings.Contains(writtenSource, "package generated") {
        t.Fatalf("expected the package flag honoured in the written file, got:\n%s", writtenSource)
    }

    if false == strings.Contains(writtenSource, "func RegisterAppServices(") {
        t.Fatalf("expected the function flag honoured in the written file, got:\n%s", writtenSource)
    }

    if false == strings.Contains(writtenSource, "NewThing") {
        t.Fatalf("expected the constructor in the written file, got:\n%s", writtenSource)
    }

    if true == strings.Contains(output, generatedFileNote) {
        t.Fatalf("expected the source to go to the file rather than the writer, got:\n%s", output)
    }

    if false == strings.Contains(output, "wiring written to "+outputPath) {
        t.Fatalf("expected the written path reported, got:\n%s", output)
    }
}

func TestGenerateCommand_NamesTheVendorDirectoryOnlyOnRequest(t *testing.T) {
    projectDirectory := newCommandFixtureProject(t)

    quiet, runErr := runGenerateCommand(t, projectDirectory, appBindSet(), GenerateConfig{})
    if nil != runErr {
        t.Fatalf("expected the generation to succeed, got %v", runErr)
    }

    if true == strings.Contains(quiet, "skipped vendor directory") {
        t.Fatalf("expected the vendor tree to stay unreported by default, got:\n%s", quiet)
    }

    verbose, runErr := runGenerateCommand(t, projectDirectory, appBindSet(), GenerateConfig{}, "--report-vendor")
    if nil != runErr {
        t.Fatalf("expected the generation to succeed, got %v", runErr)
    }

    if false == strings.Contains(verbose, "skipped vendor directory") ||
        false == strings.Contains(verbose, filepath.Join("app", "vendor")) {
        t.Fatalf("expected the vendor tree named on request, got:\n%s", verbose)
    }
}

func TestGenerateCommand_StrictCarriesEveryViolationInOneRefusal(t *testing.T) {
    projectDirectory := newCommandFixtureProject(t)

    bindSet := NewBindSet()
    bindSet.Name("ghostArgument", "app.ghost")
    bindSet.Package(commandFixtureBrokenImportPath, "broken")

    _, strictErr := runGenerateCommand(t, projectDirectory, bindSet, GenerateConfig{}, "--strict")
    if nil == strictErr {
        t.Fatalf("expected strict to fail")
    }

    var refusal *exception.Error
    if false == errors.As(strictErr, &refusal) {
        t.Fatalf("expected an exception error, got %T", strictErr)
    }

    refusalContext := refusal.Context()

    binds, _ := refusalContext["binds"].(string)
    if false == strings.Contains(binds, "ghostArgument") {
        t.Fatalf("expected the unused bind in the refusal, got %v", refusalContext)
    }

    skipped, _ := refusalContext["constructors"].(string)
    if false == strings.Contains(skipped, "NewBroken") {
        t.Fatalf("expected the skipped constructor in the refusal, got %v", refusalContext)
    }
}

func TestGenerateCommand_RefusesAnOutPathInsideAScannedDirectory(t *testing.T) {
    projectDirectory := newCommandFixtureProject(t)

    _, runErr := runGenerateCommand(
        t,
        projectDirectory,
        appBindSet(),
        GenerateConfig{},
        "--out",
        filepath.Join("app", "wiring_gen.go"),
    )
    if nil == runErr {
        t.Fatalf("expected the out path inside the scanned directory to be refused")
    }

    if false == strings.Contains(runErr.Error(), "the output path lies inside a scanned package directory") {
        t.Fatalf("unexpected error: %v", runErr)
    }
}

func TestGenerateCommand_RefusesToOverwriteAFileWithoutTheGeneratedMarker(t *testing.T) {
    projectDirectory := newCommandFixtureProject(t)

    writeCommandFixtureFile(t, projectDirectory, "config/module.go", "package config\n\nfunc Wire() {}\n")

    _, runErr := runGenerateCommand(
        t,
        projectDirectory,
        appBindSet(),
        GenerateConfig{},
        "--out",
        filepath.Join("config", "module.go"),
    )
    if nil == runErr {
        t.Fatalf("expected the foreign file to be protected")
    }

    if false == strings.Contains(runErr.Error(), "is not a generated wiring file") {
        t.Fatalf("unexpected error: %v", runErr)
    }

    preserved, readErr := os.ReadFile(filepath.Join(projectDirectory, "config", "module.go"))
    if nil != readErr || false == strings.Contains(string(preserved), "func Wire()") {
        t.Fatalf("expected the foreign file preserved, got %q (%v)", string(preserved), readErr)
    }
}

func TestGenerateCommand_ReplacesAPreviousGeneratedFile(t *testing.T) {
    projectDirectory := newCommandFixtureProject(t)

    outArgument := filepath.Join("internal", "generated", "wiring_gen.go")

    for run := 0; run < 2; run++ {
        _, runErr := runGenerateCommand(t, projectDirectory, appBindSet(), GenerateConfig{}, "--out", outArgument)
        if nil != runErr {
            t.Fatalf("run %d: %v", run, runErr)
        }
    }

    written, readErr := os.ReadFile(filepath.Join(projectDirectory, outArgument))
    if nil != readErr || false == strings.Contains(string(written), "NewThing") {
        t.Fatalf("expected the regenerated file, got %v", readErr)
    }
}

func TestGenerateCommand_AtomicWriteLeavesTheModeAndNoResidue(t *testing.T) {
    projectDirectory := newCommandFixtureProject(t)

    outArgument := filepath.Join("internal", "generated", "wiring_gen.go")

    _, runErr := runGenerateCommand(t, projectDirectory, appBindSet(), GenerateConfig{}, "--out", outArgument)
    if nil != runErr {
        t.Fatalf("run: %v", runErr)
    }

    outputPath := filepath.Join(projectDirectory, outArgument)

    fileInfo, statErr := os.Stat(outputPath)
    if nil != statErr {
        t.Fatalf("stat: %v", statErr)
    }

    if 0o644 != fileInfo.Mode().Perm() {
        t.Fatalf("expected mode 0644, got %v", fileInfo.Mode().Perm())
    }

    entries, readDirErr := os.ReadDir(filepath.Dir(outputPath))
    if nil != readDirErr {
        t.Fatalf("read dir: %v", readDirErr)
    }

    for _, entry := range entries {
        if true == strings.HasSuffix(entry.Name(), ".tmp") {
            t.Fatalf("expected no temp residue, found %s", entry.Name())
        }
    }
}

func TestGenerateCommand_ReadsTheContainmentOnPathComponents(t *testing.T) {
    hiddenProject := newCommandFixtureProject(t)
    if mkdirErr := os.MkdirAll(filepath.Join(hiddenProject, "app", "..hidden"), 0o755); nil != mkdirErr {
        t.Fatalf("mkdir: %v", mkdirErr)
    }

    _, runErr := runGenerateCommand(t, hiddenProject, appBindSet(), GenerateConfig{}, "--out", filepath.Join("app", "..hidden", "wiring_gen.go"))
    if nil == runErr || false == strings.Contains(runErr.Error(), "the output path lies inside a scanned package directory") {
        t.Fatalf("expected a dot-dot-named directory inside the scanned one to be refused, got %v", runErr)
    }

    relativeProject := newCommandFixtureProject(t)
    workingDirectory, getwdErr := os.Getwd()
    if nil != getwdErr {
        t.Fatalf("getwd: %v", getwdErr)
    }
    if chdirErr := os.Chdir(filepath.Dir(relativeProject)); nil != chdirErr {
        t.Fatalf("chdir: %v", chdirErr)
    }
    defer func() {
        _ = os.Chdir(workingDirectory)
    }()

    _, runErr = runGenerateCommand(t, filepath.Base(relativeProject), appBindSet(), GenerateConfig{}, "--out", filepath.Join(relativeProject, "app", "wiring_gen.go"))
    if nil == runErr || false == strings.Contains(runErr.Error(), "the output path cannot be related to a scanned package directory") {
        t.Fatalf("expected an output path the scanned directory cannot be related to to be refused, got %v", runErr)
    }

    siblingProject := newCommandFixtureProject(t)
    if mkdirErr := os.MkdirAll(filepath.Join(siblingProject, "appx"), 0o755); nil != mkdirErr {
        t.Fatalf("mkdir: %v", mkdirErr)
    }

    if _, runErr = runGenerateCommand(t, siblingProject, appBindSet(), GenerateConfig{}, "--out", filepath.Join("appx", "wiring_gen.go")); nil != runErr {
        t.Fatalf("expected the sibling directory to stay permitted, got %v", runErr)
    }
}

type journalCapturingLogger struct {
    loggingcontract.Logger

    lines    []string
    warnings []string
}

func (instance *journalCapturingLogger) Info(message string, context loggingcontract.Context) {
    instance.lines = append(instance.lines, message)
}

func (instance *journalCapturingLogger) Warning(message string, context loggingcontract.Context) {
    instance.warnings = append(instance.warnings, message)
}

func TestGenerateCommand_TheStdoutModeJournalsTheReportAndPrintsTheSourceAlone(t *testing.T) {
    projectDirectory := newCommandFixtureProject(t)
    command := NewGenerateCommand(appBindSet(), GenerateConfig{})
    runtimeInstance := newCommandFixtureRuntime(t, projectDirectory)

    journal := &journalCapturingLogger{Logger: logging.NewNopLogger()}
    container.MustRegister[loggingcontract.Logger](
        runtimeInstance.serviceContainer,
        logging.ServiceLogger,
        func(resolver containercontract.Resolver) (loggingcontract.Logger, error) {
            return journal, nil
        },
        container.RegisterOptions{},
    )

    output := &bytes.Buffer{}

    runErr := melodycli.DispatchCommand(
        context.Background(),
        command,
        runtimeInstance,
        []string{command.Name(), "--report-excluded"},
        output,
        melodycli.DispatchOptions{},
    )
    if nil != runErr {
        t.Fatalf("expected the generation to succeed, got %v", runErr)
    }

    if false == strings.HasPrefix(output.String(), "// Code generated by melody:wiring:generate. DO NOT EDIT.") {
        t.Fatalf("expected the source alone on the writer, got %q", output.String()[:min(output.Len(), 80)])
    }

    if true == strings.Contains(output.String(), "registered 1 constructors") {
        t.Fatalf("expected the report kept off the source stream, got:\n%s", output.String())
    }

    if false == slices.Contains(journal.lines, "registered 1 constructors") {
        t.Fatalf("expected the report journaled line by line, got %v", journal.lines)
    }

    if false == slices.ContainsFunc(journal.warnings, func(line string) bool { return strings.HasPrefix(line, "excluded by build constraints") }) {
        t.Fatalf("expected the excluded file named in the journal as a warning, got %v / %v", journal.lines, journal.warnings)
    }
}

func TestGenerateCommand_TheStdoutModeJournalsTheCoverageLossesAboveAWarningThreshold(t *testing.T) {
    projectDirectory := newCommandFixtureProject(t)
    command := NewGenerateCommand(appBindSet(), GenerateConfig{})
    runtimeInstance := newCommandFixtureRuntime(t, projectDirectory)

    journal := &bytes.Buffer{}
    container.MustRegister[loggingcontract.Logger](
        runtimeInstance.serviceContainer,
        logging.ServiceLogger,
        func(resolver containercontract.Resolver) (loggingcontract.Logger, error) {
            return logging.NewJsonLogger(journal, logging.JsonLoggerConfig{MinLevel: loggingcontract.LevelWarning}), nil
        },
        container.RegisterOptions{},
    )

    runErr := melodycli.DispatchCommand(
        context.Background(),
        command,
        runtimeInstance,
        []string{command.Name(), "--report-excluded"},
        &bytes.Buffer{},
        melodycli.DispatchOptions{},
    )
    if nil != runErr {
        t.Fatalf("expected the generation to succeed, got %v", runErr)
    }

    if false == strings.Contains(journal.String(), "excluded by build constraints") {
        t.Fatalf("expected the excluded file to survive a warning threshold, got %q", journal.String())
    }

    if true == strings.Contains(journal.String(), "registered 1 constructors") {
        t.Fatalf("expected the count of what was registered to stay information below the threshold, got %q", journal.String())
    }
}

func TestJournalLineWriter_FlushJournalsALastLineWithoutALineEnd(t *testing.T) {
    journal := &journalCapturingLogger{Logger: logging.NewNopLogger()}
    writer := &journalLineWriter{logger: journal, command: "melody:wiring:generate"}

    if _, writeErr := writer.Write([]byte("registered 2 constructors\nbind x matched no constructor argument")); nil != writeErr {
        t.Fatalf("unexpected write error: %v", writeErr)
    }

    if false == slices.Contains(journal.lines, "registered 2 constructors") || 0 != len(journal.warnings) {
        t.Fatalf("expected the ended line journaled and the pending one held, got %v / %v", journal.lines, journal.warnings)
    }

    writer.flush()

    if false == slices.Contains(journal.warnings, "bind x matched no constructor argument") {
        t.Fatalf("expected the flush to journal the pending line as a warning, got %v", journal.warnings)
    }
}

func TestJournalSharesStdout_AnswersFalseWithoutAKernelSection(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    container.MustRegister[configcontract.Configuration](
        serviceContainer,
        config.ServiceConfig,
        func(resolver containercontract.Resolver) (configcontract.Configuration, error) {
            return kernelLessConfiguration{}, nil
        },
        container.RegisterOptions{},
    )
    runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())

    if true == journalSharesStdout(runtimeInstance) {
        t.Fatalf("expected a configuration without a kernel section to be read as not stdout")
    }
}

type kernelLessConfiguration struct {
    configcontract.Configuration
}

func (instance kernelLessConfiguration) Kernel() configcontract.KernelConfiguration { return nil }

func TestJournalLineWriter_AFactOfAScanThatWorkedStaysInformation(t *testing.T) {
    journal := &bytes.Buffer{}
    writer := &journalLineWriter{
        logger:  logging.NewJsonLogger(journal, logging.JsonLoggerConfig{MinLevel: loggingcontract.LevelWarning}),
        command: "melody:wiring:generate",
    }

    for _, line := range []string{
        "registered 12 constructors",
        "skipped vendor directory: vendor/github.com/x",
        "skipped NewThing (thing.go:12): unexported",
        "bind targets were not checked: the application declares no parameters",
    } {
        writer.journalLine(line)
    }
    writer.flush()

    kept := journal.String()

    for _, fact := range []string{"registered 12 constructors", "skipped vendor directory"} {
        if true == strings.Contains(kept, fact) {
            t.Fatalf("expected %q to stay information below a warning threshold, got %q", fact, kept)
        }
    }

    for _, loss := range []string{"skipped NewThing", "bind targets were not checked"} {
        if false == strings.Contains(kept, loss) {
            t.Fatalf("expected %q to survive the warning threshold, got %q", loss, kept)
        }
    }

    if true == strings.Contains(kept, "reach constructors by argument name") {
        t.Fatalf("expected no reach warning where no bind reached anything, got %q", kept)
    }
}

func TestJournalLineWriter_TheReachOfEveryGlobalBindIsOneWarningNotOnePerBind(t *testing.T) {
    journal := &bytes.Buffer{}
    writer := &journalLineWriter{
        logger:  logging.NewJsonLogger(journal, logging.JsonLoggerConfig{MinLevel: loggingcontract.LevelWarning}),
        command: "melody:wiring:generate",
    }

    for _, line := range []string{
        "global bind logger reaches 2 constructors: NewBilling, NewInvoicing",
        "global bind clock reaches 1 constructor: NewScheduler",
        "global bind stageEnv reaches 3 constructors: NewA, NewB, NewC",
    } {
        writer.journalLine(line)
    }

    if 0 != strings.Count(journal.String(), "globalBindReach") {
        t.Fatalf("expected the reach lines to be held until the report ends, got %q", journal.String())
    }

    writer.flush()

    kept := journal.String()

    if 1 != strings.Count(kept, "reach constructors by argument name alone") {
        t.Fatalf("expected exactly one aggregate record for three binds, got %q", kept)
    }

    if false == strings.Contains(kept, "3 global binds reach constructors by argument name alone") {
        t.Fatalf("expected the message to name how many binds reached, got %q", kept)
    }

    for _, reach := range []string{"logger reaches 2 constructors", "clock reaches 1 constructor", "stageEnv reaches 3 constructors"} {
        if false == strings.Contains(kept, reach) {
            t.Fatalf("expected %q to survive inside the one record, got %q", reach, kept)
        }
    }
}

func TestGenerateCommand_ReadsTheContainmentThroughSymlinks(t *testing.T) {
    linkedOutProject := newCommandFixtureProject(t)
    if linkErr := os.Symlink(filepath.Join(linkedOutProject, "app"), filepath.Join(linkedOutProject, "generated")); nil != linkErr {
        t.Fatalf("symlink: %v", linkErr)
    }

    _, runErr := runGenerateCommand(t, linkedOutProject, appBindSet(), GenerateConfig{}, "--out", filepath.Join("generated", "wiring_gen.go"))
    if nil == runErr || false == strings.Contains(runErr.Error(), "the output path lies inside a scanned package directory") {
        t.Fatalf("expected an out path reaching the scanned directory through a link refused, got %v", runErr)
    }

    linkedScanProject := newCommandFixtureProject(t)
    if linkErr := os.Symlink(filepath.Join(linkedScanProject, "app"), filepath.Join(linkedScanProject, "applink")); nil != linkErr {
        t.Fatalf("symlink: %v", linkErr)
    }

    linkedBindSet := NewBindSet()
    linkedBindSet.Package(commandFixtureImportPath, "applink")

    _, runErr = runGenerateCommand(t, linkedScanProject, linkedBindSet, GenerateConfig{}, "--out", filepath.Join("app", "wiring_gen.go"))
    if nil == runErr || false == strings.Contains(runErr.Error(), "the output path lies inside a scanned package directory") {
        t.Fatalf("expected an out path inside a directory scanned through a link refused, got %v", runErr)
    }

    /* the directories below the link do not exist yet, so the nearest existing ancestor is the one resolved */
    _, runErr = runGenerateCommand(t, linkedOutProject, appBindSet(), GenerateConfig{}, "--out", filepath.Join("generated", "deeper", "deepest", "wiring_gen.go"))
    if nil == runErr || false == strings.Contains(runErr.Error(), "the output path lies inside a scanned package directory") {
        t.Fatalf("expected an out path under not yet created directories behind a link refused, got %v", runErr)
    }

    if _, statErr := os.Stat(filepath.Join(linkedOutProject, "app", "deeper")); false == errors.Is(statErr, os.ErrNotExist) {
        t.Fatalf("expected nothing created inside the scanned directory, got %v", statErr)
    }

    siblingProject := newCommandFixtureProject(t)
    if _, runErr = runGenerateCommand(t, siblingProject, appBindSet(), GenerateConfig{}, "--out", filepath.Join("wiring", "wiring_gen.go")); nil != runErr && true == strings.Contains(runErr.Error(), "lies inside a scanned package directory") {
        t.Fatalf("expected an out path beside the scanned directory accepted, got %v", runErr)
    }
}

func TestGenerateCommand_WritesTheReasonOfARefusedRead(t *testing.T) {
    projectDirectory := newCommandFixtureProject(t)
    outputDirectory := filepath.Join(projectDirectory, "generated_wiring")
    if mkdirErr := os.MkdirAll(outputDirectory, 0o755); nil != mkdirErr {
        t.Fatalf("mkdir: %v", mkdirErr)
    }

    output, errorOutput, runErr := runGenerateCommandOnTwoStreams(t, projectDirectory, appBindSet(), "--out", outputDirectory)
    if nil == runErr || "could not inspect the existing output file" != runErr.Error() {
        t.Fatalf("expected the directory to be refused under the refusal's own message, got %v", runErr)
    }

    expected := "could not inspect the existing output file: read " + outputDirectory + ": is a directory\n"
    if expected != errorOutput {
        t.Fatalf("expected the error stream to read %q without the repeated errno, got %q", expected, errorOutput)
    }

    if true == strings.Contains(output, "could not inspect the existing output file") {
        t.Fatalf("expected the refusal kept off the stream the generated source goes to, got %q", output)
    }
}

func TestGenerateCommand_WritesTheEscapedReasonOfARefusedWrite(t *testing.T) {
    projectDirectory := newCommandFixtureProject(t)
    /* a dangling link reads as a missing file, and the writer cannot create a directory where it stands */
    blockingFile := filepath.Join(projectDirectory, "block\x1b[2Ker")
    if linkErr := os.Symlink(filepath.Join(projectDirectory, "missing"), blockingFile); nil != linkErr {
        t.Fatalf("symlink: %v", linkErr)
    }

    output, errorOutput, runErr := runGenerateCommandOnTwoStreams(t, projectDirectory, appBindSet(), "--out", filepath.Join(blockingFile, "wiring_gen.go"))
    if nil == runErr || "could not create the output directory of the generated wiring file" != runErr.Error() {
        t.Fatalf("expected the write to be refused under the writer's own message, got %v", runErr)
    }

    expected := "could not create the output directory of the generated wiring file: mkdir " + filepath.Join(projectDirectory, `block\x1b[2Ker`) + ": file exists\n"
    if expected != errorOutput {
        t.Fatalf("expected the error stream to read %q, got %q", expected, errorOutput)
    }

    if true == strings.Contains(output, "could not create the output directory of the generated wiring file") {
        t.Fatalf("expected the refusal kept off the stream the generated source goes to, got %q", output)
    }
}

func runGenerateCommandOnTwoStreams(
    t *testing.T,
    projectDirectory string,
    bindSet *BindSet,
    arguments ...string,
) (string, string, error) {
    t.Helper()

    output := &bytes.Buffer{}
    errorOutput := &bytes.Buffer{}

    runErr := runGenerateCommandOnWriters(t, projectDirectory, bindSet, output, errorOutput, nil, arguments...)

    return output.String(), errorOutput.String(), runErr
}

func runGenerateCommandOnWriters(
    t *testing.T,
    projectDirectory string,
    bindSet *BindSet,
    writer io.Writer,
    errorWriter io.Writer,
    metadata map[string]any,
    arguments ...string,
) error {
    t.Helper()

    command := NewGenerateCommand(bindSet, GenerateConfig{})
    runtimeInstance := newCommandFixtureRuntime(t, projectDirectory)

    var runErr error
    engineCommand := &clicontract.CommandContext{
        Name:      command.Name(),
        Flags:     command.Flags(),
        Writer:    writer,
        ErrWriter: errorWriter,
        Metadata:  metadata,
        ExitErrHandler: func(context.Context, *clicontract.CommandContext, error) {
        },
        Action: func(_ context.Context, actionCommand *clicontract.CommandContext) error {
            runErr = command.Run(runtimeInstance, actionCommand)

            return runErr
        },
    }
    _ = engineCommand.Run(context.Background(), append([]string{command.Name()}, arguments...))

    return runErr
}

type failingWriter struct{}

func (instance *failingWriter) Write(payload []byte) (int, error) {
    return 0, errors.New("the output is closed")
}

func TestGenerateCommand_AFailedWriteOfTheSourceToTheOutputIsReturned(t *testing.T) {
    projectDirectory := newCommandFixtureProject(t)
    errorOutput := &bytes.Buffer{}

    runErr := runGenerateCommandOnWriters(t, projectDirectory, appBindSet(), &failingWriter{}, errorOutput, nil)
    if nil == runErr || "could not write the generated wiring to the command's output" != runErr.Error() {
        t.Fatalf("expected the failed write returned, got %v", runErr)
    }

    if false == strings.Contains(errorOutput.String(), "the output is closed") {
        t.Fatalf("expected the reason on the error stream, got %q", errorOutput.String())
    }
}

func TestGenerateCommand_TheReasonOfARefusalFollowsTheRunsCauseChainDepth(t *testing.T) {
    projectDirectory := newCommandFixtureProject(t)
    outputDirectory := filepath.Join(projectDirectory, "generated_wiring")
    if mkdirErr := os.MkdirAll(outputDirectory, 0o755); nil != mkdirErr {
        t.Fatalf("mkdir: %v", mkdirErr)
    }

    errorOutput := &bytes.Buffer{}
    runErr := runGenerateCommandOnWriters(t, projectDirectory, appBindSet(), &bytes.Buffer{}, errorOutput, map[string]any{melodycli.MetadataErrorCauseChainDepth: 1}, "--out", outputDirectory)
    if nil == runErr {
        t.Fatalf("expected the directory refused")
    }

    if "could not inspect the existing output file\n" != errorOutput.String() {
        t.Fatalf("expected the chain cut at the run's depth, got %q", errorOutput.String())
    }
}

func TestGenerateCommand_TheTargetFlagsAreNoLongerParsed(t *testing.T) {
    flagNames := make(map[string]bool)
    for _, flag := range NewGenerateCommand(NewBindSet(), GenerateConfig{}).Flags() {
        flagNames[flag.Names()[0]] = true
    }

    for _, removed := range []string{"package", "function", "scoped-function", "tags"} {
        if true == flagNames[removed] {
            t.Fatalf("expected --%s gone from the command, the target declared in GenerateConfig", removed)
        }
    }

    for _, kept := range []string{"out", "strict", "report-vendor", "report-excluded"} {
        if false == flagNames[kept] {
            t.Fatalf("expected --%s kept", kept)
        }
    }
}

func TestResolvedForContainment_KeepsTheComponentsBelowTheNearestExistingAncestorInOrder(t *testing.T) {
    projectDirectory := t.TempDir()
    if mkdirErr := os.MkdirAll(filepath.Join(projectDirectory, "real"), 0o755); nil != mkdirErr {
        t.Fatalf("mkdir: %v", mkdirErr)
    }
    if linkErr := os.Symlink(filepath.Join(projectDirectory, "real"), filepath.Join(projectDirectory, "link")); nil != linkErr {
        t.Fatalf("symlink: %v", linkErr)
    }

    resolvedProject, resolveErr := filepath.EvalSymlinks(projectDirectory)
    if nil != resolveErr {
        t.Fatalf("resolve: %v", resolveErr)
    }

    resolved := resolvedForContainment(filepath.Join(projectDirectory, "link", "first", "second", "wiring_gen.go"))
    expected := filepath.Join(resolvedProject, "real", "first", "second", "wiring_gen.go")
    if expected != resolved {
        t.Fatalf("expected %q, got %q", expected, resolved)
    }
}
