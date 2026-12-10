package migrate

import (
    "bytes"
    "context"
    "encoding/json"
    "errors"
    "fmt"
    "os"
    "path/filepath"
    "regexp"
    "strings"
    "testing"
    "time"

    "github.com/precision-soft/melody/integrations/bunorm/v4"
    "github.com/precision-soft/melody/v4/atomicfile"
    melodycli "github.com/precision-soft/melody/v4/cli"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    "github.com/uptrace/bun"
    "github.com/uptrace/bun/migrate"
)

func TestCreateCommand_WritesMigrationFileTemplate(t *testing.T) {
    database, _ := newFakeBunDatabase()
    runtimeInstance := newRuntimeWithDatabase(t, database)

    directory := t.TempDir()
    migrations := migrate.NewMigrations(migrate.WithMigrationsDirectory(directory))

    command := NewCreateCommand(migrations, resolvedDefaultOptions)

    rendered, runErr := runMigrationCommand(t, runtimeInstance, command, "--no-color", "create_users")
    if nil != runErr {
        t.Fatalf("unexpected error: %s", runErr.Error())
    }

    if false == strings.Contains(rendered, "migration file created") {
        t.Fatalf("missing success message in %q", rendered)
    }

    if false == strings.Contains(rendered, "FILES") {
        t.Fatalf("missing FILES block in %q", rendered)
    }

    entries, readErr := os.ReadDir(directory)
    if nil != readErr {
        t.Fatalf("failed to read migrations directory: %s", readErr.Error())
    }

    if 1 != len(entries) {
        t.Fatalf("expected exactly one generated file, got %d", len(entries))
    }

    fileName := entries[0].Name()
    if false == regexp.MustCompile(`^\d{14}_create_users\.go$`).MatchString(fileName) {
        t.Fatalf("generated file name %q does not match <timestamp>_<name>.go", fileName)
    }

    if false == strings.Contains(rendered, fileName) {
        t.Fatalf("generated file %q not listed in the FILES block: %q", fileName, rendered)
    }

    content, contentErr := os.ReadFile(filepath.Join(directory, fileName))
    if nil != contentErr {
        t.Fatalf("failed to read generated migration: %s", contentErr.Error())
    }

    skeleton := string(content)
    for _, expected := range []string{"package migrations", "func init()", "Migrations.MustRegister", "up migration", "down migration"} {
        if false == strings.Contains(skeleton, expected) {
            t.Fatalf("generated migration is missing %q:\n%s", expected, skeleton)
        }
    }
}

func TestCreateCommand_MissingNameFails(t *testing.T) {
    database, _ := newFakeBunDatabase()
    runtimeInstance := newRuntimeWithDatabase(t, database)

    command := NewCreateCommand(migrate.NewMigrations(), resolvedDefaultOptions)

    rendered, runErr := runMigrationCommand(t, runtimeInstance, command, "--no-color")
    if nil == runErr {
        t.Fatal("expected an error when the migration name is missing")
    }

    if false == strings.Contains(runErr.Error(), "migration name is required") {
        t.Fatalf("error = %q, want the missing-name message", runErr.Error())
    }

    if true == strings.Contains(rendered, "ERROR:") {
        t.Fatalf("the returned failure must not be pre-printed by the command, got: %q", rendered)
    }
}

func TestCreateCommand_TheMachineDocumentCarriesTheArguments(t *testing.T) {
    database, _ := newFakeBunDatabase()
    runtimeInstance := newRuntimeWithDatabase(t, database)
    migrations := migrate.NewMigrations(migrate.WithMigrationsDirectory(t.TempDir()))

    rendered, runErr := runMigrationCommand(t, runtimeInstance, NewCreateCommand(migrations, resolvedDefaultOptions), "--format=json", "create_users")
    if nil != runErr {
        t.Fatalf("unexpected error: %s", runErr.Error())
    }

    var document struct {
        Meta struct {
            Arguments []string `json:"arguments"`
        } `json:"meta"`
    }
    if decodeErr := json.Unmarshal([]byte(rendered), &document); nil != decodeErr {
        t.Fatalf("the output is not one json document: %v; got %q", decodeErr, rendered)
    }

    if 1 != len(document.Meta.Arguments) || "create_users" != document.Meta.Arguments[0] {
        t.Fatalf("meta.arguments = %v, want [create_users]", document.Meta.Arguments)
    }
}

func TestCreateCommand_RefusesANameOutsideTheGrammarBeforeTouchingAnything(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    runtimeInstance := newRuntimeWithDatabase(t, database)
    directory := t.TempDir()
    migrations := migrate.NewMigrations(migrate.WithMigrationsDirectory(directory))

    _, runErr := runMigrationCommand(t, runtimeInstance, NewCreateCommand(migrations, resolvedDefaultOptions), "--no-color", "../escape")
    if nil == runErr {
        t.Fatal("expected the name to be refused")
    }

    if false == strings.Contains(runErr.Error(), "migration name must match") {
        t.Fatalf("expected the refusal to name the grammar, got %q", runErr.Error())
    }

    if 0 != len(recorder.recordedQueries()) {
        t.Fatalf("the refusal reached the database: %v", recorder.recordedQueries())
    }

    entries, _ := os.ReadDir(directory)
    if 0 != len(entries) {
        t.Fatalf("the refusal reached the filesystem: %d entries", len(entries))
    }
}

func TestCreateCommand_RefusesANameWrittenInSeveralArgumentsBeforeTouchingAnything(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    runtimeInstance := newRuntimeWithDatabase(t, database)
    directory := t.TempDir()
    migrations := migrate.NewMigrations(migrate.WithMigrationsDirectory(directory))

    _, runErr := runMigrationCommand(t, runtimeInstance, NewCreateCommand(migrations, resolvedDefaultOptions), "--no-color", "add", "invoice", "index")
    if nil == runErr || false == strings.Contains(runErr.Error(), "migration name is one argument") {
        t.Fatalf("expected the surplus words refused, got %v", runErr)
    }

    if 0 != len(recorder.recordedQueries()) {
        t.Fatalf("the refusal reached the database: %v", recorder.recordedQueries())
    }

    entries, _ := os.ReadDir(directory)
    if 0 != len(entries) {
        t.Fatalf("the refusal reached the filesystem: %d entries", len(entries))
    }
}

func TestCreateCommand_FormatMigrationFilesSurvivesANilFile(t *testing.T) {
    command := &CreateCommand{}

    lines := command.formatMigrationFiles(nil)
    if 1 != len(lines) || "<unknown>" != lines[0] {
        t.Fatalf("lines = %v, want [<unknown>]", lines)
    }
}

func TestCreateCommand_ADirectorySyncFailureAfterTheRenameIsAWarningNotAFailure(t *testing.T) {
    previous := writeMigrationFile
    t.Cleanup(func() { writeMigrationFile = previous })
    writeMigrationFile = func(destination string, content []byte) error {
        if writeErr := atomicfile.Write(destination, content, atomicfile.WriteConfig{DirectorySyncDisabled: true}); nil != writeErr {
            return writeErr
        }

        return fmt.Errorf("%w: %w", atomicfile.ErrDirectorySync, errors.New("fsync refused by the filesystem"))
    }

    database, _ := newFakeBunDatabase()
    runtimeInstance := newRuntimeWithDatabase(t, database)
    directory := t.TempDir()
    migrations := migrate.NewMigrations(migrate.WithMigrationsDirectory(directory))

    rendered, runErr := runMigrationCommand(t, runtimeInstance, NewCreateCommand(migrations, resolvedDefaultOptions), "--no-color", "create_users")
    if nil != runErr {
        t.Fatalf("expected the run to succeed with a warning, got %v", runErr)
    }

    if false == strings.Contains(rendered, "WARNING: migration file ") || false == strings.Contains(rendered, "could not be fsynced and may not survive a crash: the directory entry could not be fsynced after the rename: fsync refused by the filesystem") {
        t.Fatalf("expected the warning to name the file and the cause, got %q", rendered)
    }

    if false == strings.Contains(rendered, "migration file created") {
        t.Fatalf("expected the success line beside the warning, got %q", rendered)
    }

    entries, _ := os.ReadDir(directory)
    if 1 != len(entries) {
        t.Fatalf("expected exactly one migration file, got %d", len(entries))
    }
}

type refusingCountingProvider struct {
    opens int
}

func (instance *refusingCountingProvider) Open(runtimeInstance containercontract.Runtime, parameters bunorm.ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error) {
    instance.opens++

    return nil, errors.New("database connection failed")
}

func (instance *refusingCountingProvider) OpenForMigration(runtimeInstance containercontract.Runtime, parameters bunorm.ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error) {
    return instance.Open(runtimeInstance, parameters, logger)
}

func newRuntimeWithProvider(t *testing.T, provider bunorm.Provider) containercontract.Runtime {
    t.Helper()

    registry, registryErr := bunorm.NewManagerRegistry(
        []bunorm.ProviderDefinition{
            bunorm.ProviderDefinition{Name: "primary", Provider: provider, Parameters: testConnectionParameters, IsDefault: true},
        },
        bunorm.ManagerRegistryConfig{Logger: logging.NewNopLogger()},
    )
    if nil != registryErr {
        t.Fatalf("failed to build manager registry: %s", registryErr.Error())
    }

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    container.MustRegister[*bunorm.ManagerRegistry](
        serviceContainer,
        DefaultManagerRegistryServiceId,
        func(resolver containercontract.Resolver) (*bunorm.ManagerRegistry, error) {
            return registry, nil
        },
        container.RegisterOptions{},
    )

    return runtime.NewRun(context.Background(), serviceContainer.NewScope())
}

func TestCreateCommand_WritesTheFileWithoutOpeningTheDatabase(t *testing.T) {
    provider := &refusingCountingProvider{}
    runtimeInstance := newRuntimeWithProvider(t, provider)

    directory := t.TempDir()
    migrations := migrate.NewMigrations(migrate.WithMigrationsDirectory(directory))

    rendered, runErr := runMigrationCommand(t, runtimeInstance, NewCreateCommand(migrations, resolvedDefaultOptions), "--no-color", "create_users")
    if nil != runErr {
        t.Fatalf("expected the file written without a database, got: %v", runErr)
    }

    if 0 != provider.opens {
        t.Fatalf("expected no database open for a file the generator writes offline, got %d", provider.opens)
    }

    entries, readErr := os.ReadDir(directory)
    if nil != readErr || 1 != len(entries) {
        t.Fatalf("expected exactly one generated file, got %d (%v)", len(entries), readErr)
    }

    if false == strings.Contains(rendered, "migration file created") {
        t.Fatalf("missing success message in %q", rendered)
    }
}

func TestCreateCommand_MissingNameNamesTheCommandsOwnFamily(t *testing.T) {
    database, _ := newFakeBunDatabase()
    runtimeInstance := newRuntimeWithDatabase(t, database)

    options := resolvedDefaultOptions
    options.CommandPrefix = "db:archive"

    _, runErr := runMigrationCommand(t, runtimeInstance, NewCreateCommand(migrate.NewMigrations(), options), "--no-color")
    if nil == runErr || false == strings.Contains(runErr.Error(), "usage: db:archive:create <name>") {
        t.Fatalf("expected the usage to name db:archive:create, got %v", runErr)
    }
}

func TestCreateCommand_RefusesAManagerTheRegistryDoesNotKnowWithoutOpeningIt(t *testing.T) {
    provider := &refusingCountingProvider{}
    runtimeInstance := newRuntimeWithProvider(t, provider)

    directory := t.TempDir()
    migrations := migrate.NewMigrations(migrate.WithMigrationsDirectory(directory))

    _, runErr := runMigrationCommand(t, runtimeInstance, NewCreateCommand(migrations, resolvedDefaultOptions), "--no-color", "--manager=nope", "create_users")
    if false == errors.Is(runErr, bunorm.ErrProviderDefinitionNotFound) {
        t.Fatalf("expected the unknown manager refused by the registry's own class, got: %v", runErr)
    }

    if 0 != provider.opens {
        t.Fatalf("expected the refusal without a database open, got %d", provider.opens)
    }

    entries, readErr := os.ReadDir(directory)
    if nil != readErr || 0 != len(entries) {
        t.Fatalf("expected no file written for a refused manager, got %d (%v)", len(entries), readErr)
    }

    _, runErr = runMigrationCommand(t, runtimeInstance, NewCreateCommand(migrations, resolvedDefaultOptions), "--no-color", "--manager=primary", "create_users")
    if nil != runErr {
        t.Fatalf("expected the registered manager admitted, got: %v", runErr)
    }

    entries, _ = os.ReadDir(directory)
    if 1 != len(entries) || 0 != provider.opens {
        t.Fatalf("expected the file written without an open for the registered manager, got %d files and %d opens", len(entries), provider.opens)
    }
}

type nilRegistryScope struct {
    containercontract.Scope
}

func (instance *nilRegistryScope) Get(ctx context.Context, serviceName string) (any, error) {
    if DefaultManagerRegistryServiceId == serviceName {
        return (*bunorm.ManagerRegistry)(nil), nil
    }

    return instance.Scope.Get(context.Background(), serviceName)
}

func TestCreateCommand_RefusesANilRegistryAsNil(t *testing.T) {
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    runtimeInstance := runtime.NewRun(context.Background(), &nilRegistryScope{Scope: serviceContainer.NewScope()})

    migrations := migrate.NewMigrations(migrate.WithMigrationsDirectory(t.TempDir()))

    _, runErr := runMigrationCommand(t, runtimeInstance, NewCreateCommand(migrations, resolvedDefaultOptions), "--no-color", "--manager=primary", "create_users")
    if nil == runErr || false == strings.Contains(runErr.Error(), "resolver returned nil value") {
        t.Fatalf("expected the nil registry refused as nil, got: %v", runErr)
    }
}

type journalRecorder struct {
    loggingcontract.Logger
    warnings []string
    paths    []string
}

func (instance *journalRecorder) Warning(message string, context loggingcontract.Context) {
    instance.warnings = append(instance.warnings, message)

    path, _ := context["path"].(string)
    instance.paths = append(instance.paths, path)
}

func TestCreateCommand_ALostReportWriteIsAWarningInTheJournalNotAFailure(t *testing.T) {
    journal := &journalRecorder{Logger: logging.NewNopLogger()}

    registry, registryErr := bunorm.NewManagerRegistry(
        []bunorm.ProviderDefinition{
            bunorm.ProviderDefinition{Name: "primary", Provider: &refusingCountingProvider{}, Parameters: testConnectionParameters, IsDefault: true},
        },
        bunorm.ManagerRegistryConfig{Logger: logging.NewNopLogger()},
    )
    if nil != registryErr {
        t.Fatalf("failed to build manager registry: %s", registryErr.Error())
    }

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    container.MustRegister[*bunorm.ManagerRegistry](
        serviceContainer,
        DefaultManagerRegistryServiceId,
        func(resolver containercontract.Resolver) (*bunorm.ManagerRegistry, error) {
            return registry, nil
        },
        container.RegisterOptions{},
    )
    container.MustRegister[loggingcontract.Logger](
        serviceContainer,
        logging.ServiceLogger,
        func(resolver containercontract.Resolver) (loggingcontract.Logger, error) {
            return journal, nil
        },
        container.RegisterOptions{},
    )
    runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())

    directory := t.TempDir()
    migrations := migrate.NewMigrations(migrate.WithMigrationsDirectory(directory))

    banner := &failingOnWriter{marker: "migration file created"}
    runErr := runMigrationCommandTo(t, banner, runtimeInstance, NewCreateCommand(migrations, resolvedDefaultOptions), "--no-color", "create_users")
    if nil != runErr {
        t.Fatalf("expected the run to succeed with its file in place, got: %v", runErr)
    }

    entries, readErr := os.ReadDir(directory)
    if nil != readErr || 1 != len(entries) {
        t.Fatalf("expected the one generated file in place, got %d (%v)", len(entries), readErr)
    }

    if 1 != len(journal.warnings) || "the report could not be written in full; the command's result is in place" != journal.warnings[0] {
        t.Fatalf("expected the lost report recorded once in the journal, got %v", journal.warnings)
    }

    if filepath.Join(directory, entries[0].Name()) != journal.paths[0] {
        t.Fatalf("expected the warning to name the file the run wrote, got %q", journal.paths[0])
    }

    document := &failingOnWriter{marker: "\"meta\""}
    runErr = runMigrationCommandTo(t, document, runtimeInstance, NewCreateCommand(migrations, resolvedDefaultOptions), "--format=json", "create_orders")
    if nil != runErr || 2 != len(journal.warnings) {
        t.Fatalf("expected the lost json document journaled the same way, got err=%v warnings=%v", runErr, journal.warnings)
    }
}

func runCreateInto(t *testing.T, config CommandConfig, arguments ...string) (string, string, error) {
    t.Helper()

    database, _ := newFakeBunDatabase()
    runtimeInstance := newRuntimeWithDatabase(t, database)

    directory := t.TempDir()
    migrations := migrate.NewMigrations(migrate.WithMigrationsDirectory(directory))

    rendered, runErr := runMigrationCommand(t, runtimeInstance, NewCreateCommand(migrations, config), append([]string{"--no-color"}, arguments...)...)

    return directory, rendered, runErr
}

func onlyCreatedFile(t *testing.T, directory string) (string, string) {
    t.Helper()

    entries, readErr := os.ReadDir(directory)
    if nil != readErr || 1 != len(entries) {
        t.Fatalf("expected exactly one file, got %d (%v)", len(entries), readErr)
    }

    content, contentErr := os.ReadFile(filepath.Join(directory, entries[0].Name()))
    if nil != contentErr {
        t.Fatalf("read: %v", contentErr)
    }

    return entries[0].Name(), string(content)
}

func expectNoCreatedFile(t *testing.T, directory string) {
    t.Helper()

    entries, readErr := os.ReadDir(directory)
    if nil != readErr || 0 != len(entries) {
        t.Fatalf("expected no file, got %d (%v)", len(entries), readErr)
    }
}

func writeCreateTemplate(t *testing.T, source string) string {
    t.Helper()

    templatePath := filepath.Join(t.TempDir(), "migration.go.tmpl")
    if writeErr := os.WriteFile(templatePath, []byte(source), 0o600); nil != writeErr {
        t.Fatalf("write template: %v", writeErr)
    }

    return templatePath
}

const namedCreateTemplate = `package {{.PackageName}}

/* {{.Name}} at {{.Version}}, 100% ours */
func init() {
    Migrations.MustRegister(up{{.Version}}, down{{.Version}})
}
`

func TestCreateCommand_WithoutATemplateWritesWhatBunsOwnGeneratorWrites(t *testing.T) {
    bunDirectory := t.TempDir()
    bunFile, bunErr := migrate.NewMigrator(nil, migrate.NewMigrations(migrate.WithMigrationsDirectory(bunDirectory))).CreateGoMigration(context.Background(), "create_users")
    if nil != bunErr {
        t.Fatalf("bun: %v", bunErr)
    }

    bunContent, readErr := os.ReadFile(bunFile.Path)
    if nil != readErr {
        t.Fatalf("read bun's file: %v", readErr)
    }

    directory, _, runErr := runCreateInto(t, resolvedDefaultOptions, "create_users")
    if nil != runErr {
        t.Fatalf("create: %v", runErr)
    }

    if _, content := onlyCreatedFile(t, directory); string(bunContent) != content {
        t.Fatalf("expected bun's template byte for byte, got:\n%s\nwant:\n%s", content, bunContent)
    }
}

func TestCreateCommand_RendersTheNamedTemplateWithNameVersionAndPackage(t *testing.T) {
    templatePath := writeCreateTemplate(t, namedCreateTemplate)

    directory, rendered, runErr := runCreateInto(t, resolvedDefaultOptions, "--"+CreateTemplateFlagName, templatePath, "create_users")
    if nil != runErr {
        t.Fatalf("create: %v", runErr)
    }

    fileName, content := onlyCreatedFile(t, directory)
    version, _, _ := strings.Cut(fileName, "_")
    want := "package migrations\n\n/* create_users at " + version + ", 100% ours */\nfunc init() {\n    Migrations.MustRegister(up" + version + ", down" + version + ")\n}\n"
    if want != content {
        t.Fatalf("expected the template rendered as written, got:\n%s\nwant:\n%s", content, want)
    }

    if false == strings.Contains(rendered, fileName) {
        t.Fatalf("expected the file listed, got %q", rendered)
    }
}

func TestCreateCommand_ATemplateThatDoesNotParseWritesNothing(t *testing.T) {
    templatePath := writeCreateTemplate(t, "package {{.PackageName\n")

    directory, _, runErr := runCreateInto(t, resolvedDefaultOptions, "--"+CreateTemplateFlagName, templatePath, "create_users")
    if nil == runErr || false == strings.Contains(runErr.Error(), "does not parse") {
        t.Fatalf("expected the parse refusal, got: %v", runErr)
    }

    expectNoCreatedFile(t, directory)
}

func TestCreateCommand_ATemplateNamingAnUnknownFieldWritesNothing(t *testing.T) {
    templatePath := writeCreateTemplate(t, "package {{.PackageName}}\n\nconst author = \"{{.Author}}\"\n")

    directory, _, runErr := runCreateInto(t, resolvedDefaultOptions, "--"+CreateTemplateFlagName, templatePath, "create_users")
    if nil == runErr || false == strings.Contains(runErr.Error(), "could not be rendered") {
        t.Fatalf("expected the render refusal, got: %v", runErr)
    }

    expectNoCreatedFile(t, directory)
}

func TestCreateCommand_AResultThatIsNotGoIsRefusedAndLeavesNoFile(t *testing.T) {
    templatePath := writeCreateTemplate(t, "package {{.PackageName}}\n\nfunc init( {\n")

    directory, _, runErr := runCreateInto(t, resolvedDefaultOptions, "--"+CreateTemplateFlagName, templatePath, "create_users")
    if nil == runErr || false == strings.Contains(runErr.Error(), "did not render a Go source file") {
        t.Fatalf("expected the source file refusal, got: %v", runErr)
    }

    expectNoCreatedFile(t, directory)
}

func TestCreateCommand_TheConfiguredPathIsTheFlagsDefault(t *testing.T) {
    templatePath := writeCreateTemplate(t, "package {{.PackageName}}\n\nconst configured = \"{{.Name}}\"\n")

    config := resolvedDefaultOptions
    config.CreateTemplatePath = templatePath

    directory, _, runErr := runCreateInto(t, config, "create_users")
    if nil != runErr {
        t.Fatalf("create: %v", runErr)
    }

    if _, content := onlyCreatedFile(t, directory); "package migrations\n\nconst configured = \"create_users\"\n" != content {
        t.Fatalf("expected the configured template, got:\n%s", content)
    }
}

func TestCreateCommand_TheFlagOverridesTheConfiguredPath(t *testing.T) {
    configuredPath := writeCreateTemplate(t, "package {{.PackageName}}\n\nconst configured = true\n")
    flagPath := writeCreateTemplate(t, "package {{.PackageName}}\n\nconst flagged = true\n")

    config := resolvedDefaultOptions
    config.CreateTemplatePath = configuredPath

    directory, _, runErr := runCreateInto(t, config, "--"+CreateTemplateFlagName, flagPath, "create_users")
    if nil != runErr {
        t.Fatalf("create: %v", runErr)
    }

    if _, content := onlyCreatedFile(t, directory); "package migrations\n\nconst flagged = true\n" != content {
        t.Fatalf("expected the flag's template, got:\n%s", content)
    }
}

func TestCreateCommand_AMissingTemplateFileIsRefusedNamingThePath(t *testing.T) {
    templatePath := filepath.Join(t.TempDir(), "absent.go.tmpl")

    directory, _, runErr := runCreateInto(t, resolvedDefaultOptions, "--"+CreateTemplateFlagName, templatePath, "create_users")
    if nil == runErr || false == strings.Contains(runErr.Error(), "could not be read") {
        t.Fatalf("expected the read refusal, got: %v", runErr)
    }

    if templatePath != exception.FromError(runErr).Context()["template"] {
        t.Fatalf("expected the refusal to name the path, got %v", exception.FromError(runErr).Context())
    }

    expectNoCreatedFile(t, directory)
}

func TestCreateCommand_RenderCreatedFileTakesTheVersionFromTheFileName(t *testing.T) {
    parsed, loadErr := loadCreateTemplate(writeCreateTemplate(t, "package {{.PackageName}}\n\nconst version = \"{{.Version}}\"\n"))
    if nil != loadErr {
        t.Fatalf("load: %v", loadErr)
    }

    content, renderErr := renderCreatedFile(parsed, "migration.go.tmpl", "create_users", &migrate.MigrationFile{Path: "/migrations/20991231235959_create_users.go"})
    if nil != renderErr || "package migrations\n\nconst version = \"20991231235959\"\n" != content {
        t.Fatalf("expected the file name's version, got %q (%v)", content, renderErr)
    }
}

func TestCreateCommand_ARenderingThatIsNotAGoSourceFileIsRefusedNamingTheTemplate(t *testing.T) {
    for name, source := range map[string]string{
        "an empty template": "",
        "no package clause": "func init() {}\n",
        "a bare statement":  "x := 1\n",
    } {
        t.Run(name, func(t *testing.T) {
            templatePath := writeCreateTemplate(t, source)

            directory, _, runErr := runCreateInto(t, resolvedDefaultOptions, "--"+CreateTemplateFlagName, templatePath, "create_users")
            if nil == runErr || false == strings.Contains(runErr.Error(), "did not render a Go source file") {
                t.Fatalf("expected the source file refusal, got: %v", runErr)
            }

            if templatePath != exception.FromError(runErr).Context()["template"] {
                t.Fatalf("expected the refusal to name the template, got %v", exception.FromError(runErr).Context())
            }

            expectNoCreatedFile(t, directory)
        })
    }
}

func TestCreateCommand_AFailedFinalWriteWithATemplateLeavesNoFile(t *testing.T) {
    previous := writeMigrationFile
    t.Cleanup(func() { writeMigrationFile = previous })
    writeMigrationFile = func(destination string, content []byte) error {
        return errors.New("rename refused by the filesystem")
    }

    templatePath := writeCreateTemplate(t, namedCreateTemplate)

    directory, _, runErr := runCreateInto(t, resolvedDefaultOptions, "--"+CreateTemplateFlagName, templatePath, "create_users")
    if nil == runErr || false == strings.Contains(runErr.Error(), "rename refused by the filesystem") {
        t.Fatalf("expected the write failure, got: %v", runErr)
    }

    expectNoCreatedFile(t, directory)
}

func TestCreateCommand_AFailedFinalWriteWithoutATemplateLeavesNoFile(t *testing.T) {
    previous := writeMigrationFile
    t.Cleanup(func() { writeMigrationFile = previous })
    writeMigrationFile = func(destination string, content []byte) error {
        return errors.New("rename refused by the filesystem")
    }

    directory, _, runErr := runCreateInto(t, resolvedDefaultOptions, "create_users")
    if nil == runErr || false == strings.Contains(runErr.Error(), "rename refused by the filesystem") {
        t.Fatalf("expected the write failure, got: %v", runErr)
    }

    expectNoCreatedFile(t, directory)
}

func TestCreateCommand_AnEmptyTemplateValueOverAConfiguredPathWritesBunsTemplate(t *testing.T) {
    bunDirectory := t.TempDir()
    bunFile, bunErr := migrate.NewMigrator(nil, migrate.NewMigrations(migrate.WithMigrationsDirectory(bunDirectory))).CreateGoMigration(context.Background(), "create_users")
    if nil != bunErr {
        t.Fatalf("bun: %v", bunErr)
    }

    bunContent, readErr := os.ReadFile(bunFile.Path)
    if nil != readErr {
        t.Fatalf("read bun's file: %v", readErr)
    }

    config := resolvedDefaultOptions
    config.CreateTemplatePath = writeCreateTemplate(t, "package {{.PackageName}}\n\nconst configured = true\n")

    directory, _, runErr := runCreateInto(t, config, "--"+CreateTemplateFlagName, "", "create_users")
    if nil != runErr {
        t.Fatalf("create: %v", runErr)
    }

    if _, content := onlyCreatedFile(t, directory); string(bunContent) != content {
        t.Fatalf("expected bun's template byte for byte, got:\n%s", content)
    }
}

func TestCreateCommand_AnEmptyJoinedTemplateValueIsRefusedByTheParserWithNoFile(t *testing.T) {
    database, _ := newFakeBunDatabase()
    runtimeInstance := newRuntimeWithDatabase(t, database)

    config := resolvedDefaultOptions
    config.CreateTemplatePath = writeCreateTemplate(t, "package {{.PackageName}}\n\nconst configured = true\n")

    directory := t.TempDir()
    command := NewCreateCommand(migrate.NewMigrations(migrate.WithMigrationsDirectory(directory)), config)

    parseErr := melodycli.DispatchCommand(
        context.Background(),
        command,
        runtimeInstance,
        []string{command.Name(), "--no-color", "--" + CreateTemplateFlagName + "=", "create_users"},
        &bytes.Buffer{},
        melodycli.DispatchOptions{},
    )
    if nil == parseErr || false == strings.Contains(parseErr.Error(), "flag needs an argument") {
        t.Fatalf("expected the parser's refusal, got: %v", parseErr)
    }

    expectNoCreatedFile(t, directory)
}

func TestCreateCommand_AFileWhoseVersionDiffersFromTheFirstRenderingsCarriesTheFileNamesVersion(t *testing.T) {
    previous := firstRenderingTime
    t.Cleanup(func() { firstRenderingTime = previous })
    firstRenderingTime = func() time.Time {
        return time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC)
    }

    templatePath := writeCreateTemplate(t, "package {{.PackageName}}\n\nconst version = \"{{.Version}}\"\n")

    directory, _, runErr := runCreateInto(t, resolvedDefaultOptions, "--"+CreateTemplateFlagName, templatePath, "create_users")
    if nil != runErr {
        t.Fatalf("create: %v", runErr)
    }

    fileName, content := onlyCreatedFile(t, directory)
    version, _, _ := strings.Cut(fileName, "_")
    if "20000101000000" == version {
        t.Fatalf("expected bun's version in the file name, got %s", fileName)
    }

    if "package migrations\n\nconst version = \""+version+"\"\n" != content {
        t.Fatalf("expected the file name's version %s, got:\n%s", version, content)
    }
}
