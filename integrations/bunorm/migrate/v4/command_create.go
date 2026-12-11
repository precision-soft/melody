package migrate

import (
    "bytes"
    "errors"
    "fmt"
    "go/parser"
    "go/token"
    "os"
    "path/filepath"
    "regexp"
    "strings"
    "text/template"
    "time"

    "github.com/precision-soft/melody/integrations/bunorm/v4"
    "github.com/precision-soft/melody/v4/atomicfile"
    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/cli/output"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/uptrace/bun/migrate"
)

/* the set bun's own nameRE accepts, enforced here so the path confinement does not rest on the pinned dependency */
var migrationNamePattern = regexp.MustCompile(`^[0-9a-z_\-]+$`)

/* CreateTemplateFlagName is the create command's flag naming a text/template file, relative to the working directory, the migration file is rendered from; CommandConfig.CreateTemplatePath is its default. */
const CreateTemplateFlagName = "template"

/* CreateTemplateData is what a create template renders against: Name is the migration name as given, Version the timestamp that prefixes the file name, PackageName the package bun's own template declares. */
type CreateTemplateData struct {
    Name        string
    Version     string
    PackageName string
}

const (
    createTemplatePackageName = "migrations"
    createVersionLayout       = "20060102150405"
)

func NewCreateCommand(migrations *migrate.Migrations, config CommandConfig) *CreateCommand {
    return &CreateCommand{base: newBaseCommand(migrations, config)}
}

type CreateCommand struct {
    base baseCommand
}

func (instance *CreateCommand) Name() string {
    return instance.base.config.CommandPrefix + ":create"
}

func (instance *CreateCommand) Description() string {
    return "Create Go migration file template"
}

func (instance *CreateCommand) Flags() []clicontract.Flag {
    return output.MergeFlags(
        output.StandardFlags(),
        []clicontract.Flag{
            instance.base.managerFlag(),
            &clicontract.StringFlag{
                Name:  CreateTemplateFlagName,
                Usage: "text/template file the migration is rendered from, relative to the working directory (defaults to bun's template)",
                Value: instance.base.config.CreateTemplatePath,
            },
        },
    )
}

func (instance *CreateCommand) Run(runtimeInstance containercontract.Runtime, commandContext *clicontract.CommandContext) error {
    return instance.base.run(instance.Name(), runtimeInstance, commandContext, instance.runCreate)
}

func (instance *CreateCommand) runCreate(
    runtimeInstance containercontract.Runtime,
    commandContext *clicontract.CommandContext,
    outputInstance *commandOutput,
) (runErr error) {
    /* the written file is the result: a lost report is journaled, since a failed exit invites a re-run that creates a second migration */
    outputInstance.reportLostWritesTo(instance.base.journal(runtimeInstance))

    migrationName := ""
    arguments := commandContext.Args().Slice()
    if 0 < len(arguments) {
        migrationName = arguments[0]
    }

    if "" == migrationName {
        return exception.NewError("migration name is required (usage: "+instance.Name()+" <name>)", map[string]any{"usage": instance.Name() + " <name>"}, nil)
    }

    /* a name written in several words would otherwise lose every word but the first */
    if 1 < len(arguments) {
        return exception.NewError("migration name is one argument (usage: "+instance.Name()+" <name>)", map[string]any{"usage": instance.Name() + " <name>", "arguments": len(arguments)}, nil)
    }

    if false == migrationNamePattern.MatchString(migrationName) {
        return exception.NewError(
            "migration name must match "+migrationNamePattern.String(),
            map[string]any{"name": migrationName},
            nil,
        )
    }

    managerName := instance.base.managerLabel(commandContext)

    if defaultManagerLabel != managerName {
        registry, registryErr := instance.base.resolveRegistry(runtimeInstance)
        if nil != registryErr {
            return registryErr
        }

        if false == registry.HasProviderDefinition(managerName) {
            return exception.NewError(
                "manager is not registered in the manager registry",
                map[string]any{"manager": managerName},
                bunorm.ErrProviderDefinitionNotFound,
            )
        }
    }

    migrator, migratorErr := instance.base.newFileMigrator()
    if nil != migratorErr {
        return migratorErr
    }

    templatePath := commandContext.String(CreateTemplateFlagName)

    var parsedTemplate *template.Template
    var templateOptions []migrate.GoMigrationOption
    if "" != templatePath {
        loaded, loadErr := loadCreateTemplate(templatePath)
        if nil != loadErr {
            return loadErr
        }

        rendered, renderErr := renderCreateTemplate(loaded, templatePath, migrationName, firstRenderingTime().UTC().Format(createVersionLayout))
        if nil != renderErr {
            return renderErr
        }

        parsedTemplate = loaded
        templateOptions = append(templateOptions, migrate.WithGoTemplate(sprintfVerbatim(rendered)))
    }

    files, createErr := migrator.CreateGoMigration(runtimeInstance.Context(), migrationName, templateOptions...)
    if nil != createErr {
        return createErr
    }

    if nil != parsedTemplate && nil != files && "" != files.Path {
        content, contentErr := renderCreatedFile(parsedTemplate, templatePath, migrationName, files)
        if nil != contentErr {
            _ = os.Remove(files.Path)

            return contentErr
        }

        files.Content = content
    }

    /* bun wrote the file with a plain os.WriteFile, so it is rewritten atomically and durably */
    if nil != files && "" != files.Path {
        if finishErr := writeMigrationFile(files.Path, []byte(files.Content)); nil != finishErr {
            /* the file is in place, so a failed directory fsync warns: a failure would invite a re-run creating a second migration */
            if false == errors.Is(finishErr, atomicfile.ErrDirectorySync) {
                /* any other failure answered before the rename, so bun's file is removed with or without a template: a failed command leaves no migration a re-run would double */
                _ = os.Remove(files.Path)

                return finishErr
            }

            outputInstance.printWarning(fmt.Sprintf("migration file %s is in place, but its directory entry could not be fsynced and may not survive a crash: %s", files.Path, finishErr.Error()))
        }
    }

    if nil != files {
        outputInstance.resultWrittenTo(files.Path)
    }

    outputInstance.printSuccess("migration file created")

    fileLines := instance.formatMigrationFiles(files)
    outputInstance.newline()
    outputInstance.printFilesBlock(fileLines)

    if true == outputInstance.wantsDetail() {
        outputInstance.newline()
        outputInstance.printDetailsBlock(map[string]string{
            "manager": managerName,
            "name":    migrationName,
        })
    }

    return nil
}

func (instance *CreateCommand) formatMigrationFiles(file *migrate.MigrationFile) []string {
    lines := make([]string, 0)

    if nil == file {
        return append(lines, "<unknown>")
    }

    if "" != file.Path {
        lines = append(lines, file.Path)
        return lines
    }

    if "" != file.Name {
        lines = append(lines, file.Name)
        return lines
    }

    lines = append(lines, "<unknown>")

    return lines
}

func loadCreateTemplate(templatePath string) (*template.Template, error) {
    source, readErr := os.ReadFile(templatePath)
    if nil != readErr {
        return nil, exception.NewError("migration template could not be read", map[string]any{"template": templatePath}, readErr)
    }

    parsed, parseErr := template.New(filepath.Base(templatePath)).Option("missingkey=error").Parse(string(source))
    if nil != parseErr {
        return nil, exception.NewError("migration template does not parse", map[string]any{"template": templatePath}, parseErr)
    }

    return parsed, nil
}

func renderCreateTemplate(parsed *template.Template, templatePath string, migrationName string, version string) (string, error) {
    var rendered bytes.Buffer
    if executeErr := parsed.Execute(&rendered, CreateTemplateData{Name: migrationName, Version: version, PackageName: createTemplatePackageName}); nil != executeErr {
        return "", exception.NewError("migration template could not be rendered", map[string]any{"template": templatePath}, executeErr)
    }

    /* a whole source file: go/format alone admits an empty source, a bare statement or declarations without a package clause */
    if _, parseErr := parser.ParseFile(token.NewFileSet(), templatePath, rendered.Bytes(), parser.AllErrors); nil != parseErr {
        return "", exception.NewError("migration template did not render a Go source file", map[string]any{"template": templatePath}, parseErr)
    }

    return rendered.String(), nil
}

/* rendered again under the version bun put in the file name, which differs from the first render's when the second turned between the two */
func renderCreatedFile(parsed *template.Template, templatePath string, migrationName string, files *migrate.MigrationFile) (string, error) {
    version, _, _ := strings.Cut(filepath.Base(files.Path), "_")

    return renderCreateTemplate(parsed, templatePath, migrationName, version)
}

/* firstRenderingTime is the clock of the rendering judged before bun is called, held in a variable so a test can put it in another second than bun's file name. */
var firstRenderingTime = time.Now

/* writeMigrationFile is the final write of a created migration, held in a variable so a test can make it fail after the rendering. */
var writeMigrationFile = finishFileAtomically

/* bun formats its template with the package name as the one argument, which the trailing zero-width verb consumes */
func sprintfVerbatim(content string) string {
    return strings.ReplaceAll(content, "%", "%%") + "%.0s"
}

var _ clicontract.Command = (*CreateCommand)(nil)
