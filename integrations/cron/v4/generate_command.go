package cron

import (
    "fmt"
    "os"
    "path/filepath"
    "sort"
    "strings"
    "time"

    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/cli/output"
    melodyconfig "github.com/precision-soft/melody/v4/config"
    configcontract "github.com/precision-soft/melody/v4/config/contract"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

/* the generator's flags, named as a deployment's scripts spell them */
const (
    OutputFlagName               = "out"
    LogsDirectoryFlagName        = "logs-directory"
    BinaryFlagName               = "binary"
    DefaultUserFlagName          = "user"
    HeartbeatPathFlagName        = "heartbeat-path"
    HeartbeatCommandFlagName     = "heartbeat-command"
    HeartbeatDestinationFlagName = "heartbeat-destination"
    TemplateFlagName             = "template"
    PruneFlagName                = "prune"
    ImageFlagName                = "image"
    NamespaceFlagName            = "namespace"
    RestartPolicyFlagName        = "restart-policy"
)

const heartbeatDestinationDefault = "default"

/* GenerateCommandName is the name the generator registers under. */
const GenerateCommandName = "melody:cron:generate"

/* the codes of the generator's envelope, which a deployment reading the json output matches on */
const (
    HeartbeatIgnoredWarningCode         = "cron.heartbeatIgnored"
    LogDirectoryOwnerUnknownWarningCode = "cron.logDirectoryOwnerUnknown"
    NothingToWriteWarningCode           = "cron.nothingToWrite"
    GenerateFailedErrorCode             = "cron.generateFailed"
)

/* DefaultGeneratorDirectoryMode is the permission the generator creates its directories with when GeneratorConfig.DirectoryMode is left out. */
const DefaultGeneratorDirectoryMode os.FileMode = 0o755

/* GeneratorConfig declares how melody:cron:generate writes. */
type GeneratorConfig struct {
    /* DirectoryMode is the creation mode of every directory the generator creates, DefaultGeneratorDirectoryMode when left out; see the README. */
    DirectoryMode os.FileMode

    /* LogsDirectoryCheckDisabled skips the root generator's judgement of the logs directory and its subdirectories, for hosts whose mode bits misjudge the entries' users. */
    LogsDirectoryCheckDisabled bool
}

type resolvedGenerator struct {
    directoryMode              os.FileMode
    logsDirectoryCheckDisabled bool
}

func resolveGeneratorConfig(config GeneratorConfig) (resolvedGenerator, error) {
    directoryMode := config.DirectoryMode
    if 0 == directoryMode {
        directoryMode = DefaultGeneratorDirectoryMode
    }

    if 0 != directoryMode&^os.ModePerm || 0o700 != directoryMode&0o700 {
        return resolvedGenerator{}, exception.NewError(
            "the directory mode must be an octal permission that lets the owner read, write and search",
            exceptioncontract.Context{"field": "ModuleConfig.Generator.DirectoryMode", "value": fmt.Sprintf("%#o", uint32(directoryMode))},
            nil,
        )
    }

    return resolvedGenerator{directoryMode: directoryMode, logsDirectoryCheckDisabled: config.LogsDirectoryCheckDisabled}, nil
}

type GenerateCommand struct {
    configuration *Configuration
    templates     map[string]Template
    generator     resolvedGenerator
}

/* newGenerateCommand builds the generator over the builtin dialects and then the given templates, a template named as an installed one replacing it, which is how an application overrides a builtin dialect. */
func newGenerateCommand(configuration *Configuration, templates []Template, generator resolvedGenerator) *GenerateCommand {
    if nil == configuration {
        configuration = NewConfiguration()
    }

    command := &GenerateCommand{
        configuration: configuration,
        templates:     make(map[string]Template),
        generator:     generator,
    }

    for _, builtinTemplate := range BuiltinTemplates() {
        command.installTemplate(builtinTemplate)
    }

    for _, template := range templates {
        command.installTemplate(template)
    }

    return command
}

func (instance *GenerateCommand) installTemplate(template Template) {
    instance.templates[template.Name()] = template
}

func (instance *GenerateCommand) Name() string {
    return GenerateCommandName
}

func (instance *GenerateCommand) Description() string {
    return "generate the crontab file from the cron configuration registry"
}

func (instance *GenerateCommand) Flags() []clicontract.Flag {
    return output.MergeFlags(output.StandardFlags(), instance.ownFlags())
}

/* ownFlags keeps the generator's flags apart from the standard set, since the framework rewrites -v/-vv into --verbosity for every command and a command without the standard flags fails with "flag provided but not defined". */
func (instance *GenerateCommand) ownFlags() []clicontract.Flag {
    return []clicontract.Flag{
        &clicontract.StringFlag{
            Name:  OutputFlagName,
            Usage: "path where the crontab will be written; overrides the melody.cron.destination_file parameter",
        },
        &clicontract.StringFlag{
            Name:  LogsDirectoryFlagName,
            Usage: "directory used in the log redirection of generated entries; overrides the melody.cron.logs_directory parameter",
        },
        &clicontract.StringFlag{
            Name:  BinaryFlagName,
            Usage: "absolute path of the binary referenced in crontab entries; overrides the melody.cron.binary parameter; defaults to the running binary when both are empty",
        },
        &clicontract.StringFlag{
            Name:  DefaultUserFlagName,
            Usage: "system user that runs each entry when the command does not specify one; overrides the melody.cron.user parameter",
        },
        &clicontract.StringFlag{
            Name:  HeartbeatPathFlagName,
            Usage: "if set, a 'touch <path>' entry runs every minute as the default user; overrides the melody.cron.heartbeat.path parameter and the melody.cron.heartbeat.enabled opt-in (which auto-derives <logs-directory>/heartbeat.crontab when neither is set)",
        },
        &clicontract.StringSliceFlag{
            Name:  HeartbeatCommandFlagName,
            Usage: "argv tokens for a custom heartbeat command (repeat to add tokens). When set, overrides --heartbeat-path",
        },
        &clicontract.StringSliceFlag{
            Name:  HeartbeatDestinationFlagName,
            Usage: "restrict the heartbeat to the listed destinations (repeat for multiple). Use 'default' for the --out destination, an absolute path for an explicit file, or a relative path matched against dir(--out). When unset, the heartbeat goes to every destination",
        },
        &clicontract.StringFlag{
            Name:  TemplateFlagName,
            Usage: "name of the registered template that will render the entries; overrides the melody.cron.template parameter (default: crontab). Built-in templates: crontab, crontab-no-user, k8s",
        },
        &clicontract.BoolFlag{
            Name:  PruneFlagName,
            Usage: "empty the destinations in dir(--out) that this generator wrote earlier for this application and this run no longer produces, so an entry retired or moved between versions stops running. Only files carrying the current template's ownership line for this application are touched — a file another application wrote, or one written before the line named the application, is left alone — and destinations outside dir(--out) are never swept",
        },
        &clicontract.StringFlag{
            Name:  ImageFlagName,
            Usage: "container image used by the k8s template; overrides the melody.cron.k8s.image parameter (required by the k8s template)",
        },
        &clicontract.StringFlag{
            Name:  NamespaceFlagName,
            Usage: "namespace set on the k8s CronJob manifests; overrides the melody.cron.k8s.namespace parameter (omitted when empty)",
        },
        &clicontract.StringFlag{
            Name:  RestartPolicyFlagName,
            Usage: "restartPolicy set on the k8s CronJob pod template; overrides the melody.cron.k8s.restart_policy parameter (default: OnFailure)",
        },
    }
}

func (instance *GenerateCommand) Run(
    runtimeInstance containercontract.Runtime,
    commandContext *clicontract.CommandContext,
) error {
    configuration, configurationErr := configurationFromRuntime(runtimeInstance)
    if nil != configurationErr {
        return configurationErr
    }

    return instance.runWithConfiguration(commandContext, configuration)
}

func (instance *GenerateCommand) resolveTemplate(name string) (Template, error) {
    template, exists := instance.templates[name]
    if false == exists {
        registered := make([]string, 0, len(instance.templates))
        for templateName := range instance.templates {
            registered = append(registered, templateName)
        }
        sort.Strings(registered)

        return nil, exception.NewError(
            fmt.Sprintf("cron: no template registered with name %q (registered: %s); register it through ModuleConfig.Templates", name, strings.Join(registered, ", ")),
            exceptioncontract.Context{
                "requestedTemplate":   name,
                "registeredTemplates": registered,
            },
            ErrTemplateNotFound,
        )
    }

    return template, nil
}

type runOptions struct {
    /* logDirectoryOwnership collects, for the run, the log directories created for an entry whose user the generating host does not know */
    logDirectoryOwnership *logDirectoryOwnership
    directoryMode         os.FileMode
    logsDirectoryCheckOff bool
    template              Template
    outputPath            string
    logsDirectory         string
    binary                string
    defaultUserName       string
    heartbeatPath         string
    heartbeatCommand      []string
    heartbeatRequested    []string
    heartbeatEnabled      bool
    prune                 bool
    applicationName       string
    image                 string
    namespace             string
    restartPolicy         string
}

func (instance *runOptions) rendersK8s() bool {
    return TemplateNameK8s == instance.template.Name()
}

/* reportWarning is a non-fatal finding the run wants in its report on both branches: a warning line in text mode, an envelope warning under --format=json. */
type reportWarning struct {
    code    string
    message string
}

func (instance *GenerateCommand) runWithConfiguration(
    commandContext *clicontract.CommandContext,
    configuration configcontract.Configuration,
) (runErr error) {
    startedAt := time.Now()
    option, normalizeOptionErr := output.NormalizeOptions(output.ParseOptionsFromCommand(commandContext))
    if nil != normalizeOptionErr {
        return normalizeOptionErr
    }

    writes := ([]destinationWrite)(nil)
    pruned := ([]string)(nil)
    emptyMessage := ""
    warnings := ([]reportWarning)(nil)

    /* the cli silences the error line under --format=json, so every path must leave a document */
    defer func() {
        runErr = instance.reportWrites(commandContext, option, startedAt, writes, pruned, emptyMessage, warnings, runErr)
    }()

    options, resolveErr := instance.resolveRunOptions(commandContext, configuration)
    if nil != resolveErr {
        return resolveErr
    }

    /* the k8s template ignores the heartbeat, so an explicitly requested one is reported as dropped rather than swallowed or refused */
    if true == options.heartbeatEnabled && true == options.rendersK8s() {
        warnings = append(warnings, reportWarning{
            code:    HeartbeatIgnoredWarningCode,
            message: "cron: heartbeat options are set but the k8s template ignores them; no liveness CronJob will be generated — model cluster liveness with a dedicated scheduled command instead",
        })
    }

    if false == options.heartbeatEnabled && 0 < len(options.heartbeatRequested) && false == options.rendersK8s() {
        warnings = append(warnings, reportWarning{
            code:    HeartbeatIgnoredWarningCode,
            message: "cron: heartbeat destinations are set but no heartbeat is configured; pass --heartbeat-path or --heartbeat-command, or drop --heartbeat-destination",
        })
    }

    entries, collectErr := instance.collectScheduledEntries(options)

    /* a directory left root's stays so after a refused run, which the re-run does not create again to warn about */
    for _, unowned := range options.logDirectoryOwnership.unowned {
        warnings = append(warnings, reportWarning{
            code:    LogDirectoryOwnerUnknownWarningCode,
            message: unowned.warningMessage(),
        })
    }

    if nil != collectErr {
        return collectErr
    }

    writeErr := (error)(nil)
    writes, pruned, emptyMessage, writeErr = instance.writeDestinations(options, entries)

    return writeErr
}

func (instance *GenerateCommand) resolveRunOptions(
    commandContext *clicontract.CommandContext,
    configuration configcontract.Configuration,
) (*runOptions, error) {
    options := &runOptions{directoryMode: instance.generator.directoryMode, logsDirectoryCheckOff: instance.generator.logsDirectoryCheckDisabled}

    templateName, templateNameErr := resolveDefault(commandContext, configuration, TemplateFlagName, ParameterTemplate)
    if nil != templateNameErr {
        return nil, templateNameErr
    }

    if "" == templateName {
        templateName = TemplateNameCrontab
    }

    template, templateLookupErr := instance.resolveTemplate(templateName)
    if nil != templateLookupErr {
        return nil, templateLookupErr
    }

    applicationName, applicationNameErr := applicationIdentity(configuration)
    if nil != applicationNameErr {
        return nil, applicationNameErr
    }
    options.applicationName = applicationName

    options.template = template

    /* the k8s template ignores the heartbeat, so no heartbeat path is derived for it; an explicitly requested one still flows through so the run can warn that it is dropped */
    isK8s := options.rendersK8s()

    /* a dialect that renders no user column never needs a user to place the heartbeat line */
    rendersUserColumn := template.RendersUserColumn()

    outputPath, outputPathErr := resolveDefaultPath(commandContext, configuration, OutputFlagName, ParameterDestinationFile)
    if nil != outputPathErr {
        return nil, outputPathErr
    }

    if "" == outputPath {
        return nil, exception.NewError(
            "cron: no output path configured; set the cli flag or the MELODY_CRON_DESTINATION_FILE key",
            exceptioncontract.Context{
                "flag":      OutputFlagName,
                "parameter": ParameterDestinationFile,
            },
            ErrNoOutputPath,
        )
    }

    absoluteOutputPath, outputPathAbsoluteErr := filepath.Abs(outputPath)
    if nil != outputPathAbsoluteErr {
        return nil, exception.NewError(
            "cron: could not resolve absolute path for output",
            exceptioncontract.Context{"path": outputPath},
            outputPathAbsoluteErr,
        )
    }
    options.outputPath = absoluteOutputPath

    logsDirectory, logsDirectoryErr := resolveDefaultPath(commandContext, configuration, LogsDirectoryFlagName, ParameterLogsDirectory)
    if nil != logsDirectoryErr {
        return nil, logsDirectoryErr
    }

    if "" != logsDirectory {
        absoluteLogsDirectory, logsDirectoryAbsoluteErr := filepath.Abs(logsDirectory)
        if nil != logsDirectoryAbsoluteErr {
            return nil, exception.NewError(
                "cron: could not resolve absolute path for logs directory",
                exceptioncontract.Context{"path": logsDirectory},
                logsDirectoryAbsoluteErr,
            )
        }
        logsDirectory = absoluteLogsDirectory
    }
    options.logsDirectory = logsDirectory

    /* a relative melody.cron.binary is anchored under the project like its three sibling paths, while a relative --binary keeps the shell's convention */
    binary, binaryErr := resolveDefaultPath(commandContext, configuration, BinaryFlagName, ParameterBinary)
    if nil != binaryErr {
        return nil, binaryErr
    }

    options.binary = binary
    defaultUserName, defaultUserNameErr := resolveDefault(commandContext, configuration, DefaultUserFlagName, ParameterUser)
    if nil != defaultUserNameErr {
        return nil, defaultUserNameErr
    }

    options.defaultUserName = defaultUserName

    heartbeatPath, heartbeatPathErr := resolveDefaultPath(commandContext, configuration, HeartbeatPathFlagName, ParameterHeartbeatPath)
    if nil != heartbeatPathErr {
        return nil, heartbeatPathErr
    }

    options.heartbeatCommand = commandContext.StringSlice(HeartbeatCommandFlagName)

    if "" == heartbeatPath {
        autoEnabled, autoEnabledErr := isHeartbeatAutoEnabled(configuration)
        if nil != autoEnabledErr {
            return nil, autoEnabledErr
        }

        /* a malformed heartbeat opt-in fails under every template, while the derived path stays crontab-only so the k8s template never arms the dropped-heartbeat warning on a setting nobody made */
        if true == autoEnabled && false == isK8s && 0 == len(options.heartbeatCommand) {
            if "" == logsDirectory {
                return nil, exception.NewError(
                    "cron: "+ParameterHeartbeatEnabled+" enables the heartbeat, whose path is derived from the logs directory, and no logs directory nor heartbeat path is set; pass --logs-directory or --heartbeat-path, or turn the opt-in off",
                    exceptioncontract.Context{"parameter": ParameterHeartbeatEnabled, "flag": LogsDirectoryFlagName},
                    ErrHeartbeatPathUnresolved,
                )
            }

            heartbeatPath = filepath.Join(logsDirectory, "heartbeat.crontab")
        }
    }
    if "" != heartbeatPath {
        absoluteHeartbeatPath, heartbeatPathAbsoluteErr := filepath.Abs(heartbeatPath)
        if nil != heartbeatPathAbsoluteErr {
            return nil, exception.NewError(
                "cron: could not resolve absolute path for heartbeat path",
                exceptioncontract.Context{"path": heartbeatPath},
                heartbeatPathAbsoluteErr,
            )
        }
        heartbeatPath = absoluteHeartbeatPath
    }
    options.heartbeatPath = heartbeatPath

    options.heartbeatRequested = commandContext.StringSlice(HeartbeatDestinationFlagName)
    options.heartbeatEnabled = 0 < len(options.heartbeatCommand) || "" != options.heartbeatPath
    options.prune = commandContext.Bool(PruneFlagName)

    image, imageErr := resolveDefault(commandContext, configuration, ImageFlagName, ParameterImage)
    if nil != imageErr {
        return nil, imageErr
    }

    options.image = image
    namespace, namespaceErr := resolveDefault(commandContext, configuration, NamespaceFlagName, ParameterNamespace)
    if nil != namespaceErr {
        return nil, namespaceErr
    }

    options.namespace = namespace
    restartPolicy, restartPolicyErr := resolveDefault(commandContext, configuration, RestartPolicyFlagName, ParameterRestartPolicy)
    if nil != restartPolicyErr {
        return nil, restartPolicyErr
    }

    options.restartPolicy = restartPolicy

    if true == options.heartbeatEnabled && true == rendersUserColumn && "" == options.defaultUserName {
        return nil, exception.NewError(
            "cron: heartbeat is configured but no user is set; pass --user, set the MELODY_CRON_USER key, or remove the heartbeat",
            exceptioncontract.Context{
                "flag":      DefaultUserFlagName,
                "parameter": ParameterUser,
                "template":  template.Name(),
            },
            ErrHeartbeatUserMissing,
        )
    }

    return options, nil
}

func (instance *GenerateCommand) collectScheduledEntries(options *runOptions) ([]Entry, error) {
    options.logDirectoryOwnership = &logDirectoryOwnership{rendersUserColumn: options.template.RendersUserColumn(), judgementDisabled: options.logsDirectoryCheckOff}

    /* only the crontab template redirects output to a log file; the k8s template logs to stdout, so it does not inherit the logs-directory requirement */
    requiresLogPath := false == options.rendersK8s()

    scheduledCommands := instance.configuration.Entries()
    if rootErr := createTheLogsRoot(scheduledCommands, options, requiresLogPath); nil != rootErr {
        return nil, rootErr
    }

    if 0 == len(scheduledCommands) {
        return []Entry{}, nil
    }

    needsDefaultBinary := false
    for _, scheduled := range scheduledCommands {
        if 0 < len(scheduled.Config.Command) {
            continue
        }
        needsDefaultBinary = true
        break
    }

    binary := options.binary
    if true == needsDefaultBinary {
        resolvedBinary, binaryErr := resolveBinaryPath(binary)
        if nil != binaryErr {
            return nil, binaryErr
        }

        binary = resolvedBinary
    }
    options.binary = binary

    entries := make([]Entry, 0, len(scheduledCommands))
    for _, scheduled := range scheduledCommands {
        config := scheduled.Config

        expanded, expandErr := expandEntriesForCommand(scheduled.CommandName, &config, binary, options.defaultUserName, options.logsDirectory, requiresLogPath, options.logDirectoryOwnership, options.directoryMode)
        if nil != expandErr {
            return nil, expandErr
        }

        entries = append(entries, expanded...)
    }

    return entries, nil
}

type destinationWrite struct {
    Destination   string `json:"destination"`
    Entries       int    `json:"entries"`
    HeartbeatOnly bool   `json:"heartbeatOnly"`
}

/* reportWrites is the generator's one report door, reached from the run's defer on every path: text lines, or the single machine-readable document under --format=json carrying the failure beside what was already written. The summary is the command's whole result, so --quiet does not silence it. The run's failure stays the returned verdict; a rendering failure becomes one only when the run succeeded, and in text mode the failure travels alone for the cli entry point to print. */
func (instance *GenerateCommand) reportWrites(
    commandContext *clicontract.CommandContext,
    options output.Options,
    startedAt time.Time,
    writes []destinationWrite,
    pruned []string,
    emptyMessage string,
    warnings []reportWarning,
    runErr error,
) error {
    if true == output.IsJsonFormat(options.Format) {
        meta := output.NewMeta(instance.Name(), output.MetaConfig{Options: options, StartedAt: startedAt, Duration: time.Since(startedAt)})
        envelope := output.NewEnvelope(meta)

        if nil == writes {
            writes = []destinationWrite{}
        }

        /* pruned is an empty list rather than null when nothing was swept, so the field keeps its json type on every outcome */
        if nil == pruned {
            pruned = []string{}
        }

        envelope.Data = map[string]any{"writes": writes, "pruned": pruned}

        for _, warning := range warnings {
            envelope.Warnings = append(envelope.Warnings, output.NewWarning(warning.code, warning.message, nil))
        }

        if "" != emptyMessage {
            envelope.Warnings = append(envelope.Warnings, output.NewWarning(NothingToWriteWarningCode, emptyMessage, nil))
        }

        if nil != runErr {
            /* the envelope carries the failure's details and cause, and details stays an object when the failure carries no context, so the field keeps its json type on every failure */
            envelope.SetError(
                GenerateFailedErrorCode,
                "the cron manifest generation failed",
                output.ErrorConfig{
                    Details: errorDetailsOf(runErr),
                    Cause:   errorCauseOf(runErr),
                },
            )
        }

        renderErr := output.Render(commandContext.Writer, envelope, options)
        if nil != runErr {
            return runErr
        }

        return renderErr
    }

    for _, warning := range warnings {
        _, _ = fmt.Fprintln(commandContext.Writer, warning.message)
    }

    /* a run that fails part way still prints what it wrote and pruned, since emptying is irreversible and the operator needs to know which manifests were blanked */
    if nil != runErr {
        printDestinationWrites(commandContext, writes)
        printPrunedDestinations(commandContext, pruned)

        return runErr
    }

    if "" != emptyMessage {
        _, _ = fmt.Fprintln(commandContext.Writer, emptyMessage)

        printPrunedDestinations(commandContext, pruned)

        return nil
    }

    printDestinationWrites(commandContext, writes)

    printPrunedDestinations(commandContext, pruned)

    return nil
}

func printDestinationWrites(commandContext *clicontract.CommandContext, writes []destinationWrite) {
    for _, write := range writes {
        if true == write.HeartbeatOnly {
            _, _ = fmt.Fprintf(commandContext.Writer, "wrote heartbeat-only crontab to %s\n", write.Destination)
        } else {
            _, _ = fmt.Fprintf(commandContext.Writer, "wrote %d entries to %s\n", write.Entries, write.Destination)
        }
    }
}

func printPrunedDestinations(commandContext *clicontract.CommandContext, pruned []string) {
    for _, destination := range pruned {
        _, _ = fmt.Fprintf(commandContext.Writer, "pruned %s\n", destination)
    }
}

func resolveBinaryPath(explicit string) (string, error) {
    if "" == explicit {
        resolved, resolveErr := os.Executable()
        if nil != resolveErr {
            return "", exception.NewError(
                "cron: could not resolve the running executable path",
                nil,
                resolveErr,
            )
        }

        explicit = resolved
    }

    absolute, absoluteErr := filepath.Abs(explicit)
    if nil != absoluteErr {
        return "", exception.NewError(
            "cron: could not resolve absolute path for binary",
            exceptioncontract.Context{"path": explicit},
            absoluteErr,
        )
    }

    return absolute, nil
}

/* configurationFromRuntime resolves through the run's scope with the container as the fallback, so a scope-level substitution of the configuration is honoured. */
func configurationFromRuntime(runtimeInstance containercontract.Runtime) (configcontract.Configuration, error) {
    configuration, fromRuntimeErr := runtime.FromRuntime[configcontract.Configuration](runtimeInstance, melodyconfig.ServiceConfig)
    if nil != fromRuntimeErr {
        return nil, exception.NewError(
            "cron: could not resolve the configuration service from the runtime",
            exceptioncontract.Context{"service": melodyconfig.ServiceConfig},
            fromRuntimeErr,
        )
    }

    return configuration, nil
}

/* applicationIdentity answers the application's cli name, which the ownership line names. A configuration without a cli configuration answers the empty name, which the sweep refuses, and a name carrying a control character is refused before anything renders, since the ownership line has to be one line to be read back. */
func applicationIdentity(configuration configcontract.Configuration) (string, error) {
    cliConfiguration := configuration.Cli()
    if true == exception.IsNil(cliConfiguration) {
        return "", nil
    }

    applicationName := strings.TrimSpace(cliConfiguration.Name())
    if applicationNameErr := ValidateApplicationName(applicationName); nil != applicationNameErr {
        return "", applicationNameErr
    }

    return applicationName, nil
}

func resolveDefault(
    commandContext *clicontract.CommandContext,
    configuration configcontract.Configuration,
    flagName string,
    parameterName string,
) (string, error) {
    if value, typed := typedFlagValue(commandContext, flagName); true == typed {
        return value, nil
    }

    return parameterValue(configuration, parameterName)
}

/* resolveDefaultPath is resolveDefault for a path: a relative path from a parameter is anchored at the project directory, as melody anchors MELODY_LOG_PATH, kernel.logs_directory and kernel.cache_directory, while one typed as a cli flag stays relative to the working directory the shell resolves it against. */
func resolveDefaultPath(
    commandContext *clicontract.CommandContext,
    configuration configcontract.Configuration,
    flagName string,
    parameterName string,
) (string, error) {
    if value, typed := typedFlagValue(commandContext, flagName); true == typed {
        return value, nil
    }

    value, valueErr := parameterValue(configuration, parameterName)
    if nil != valueErr {
        return "", valueErr
    }

    /* a configuration that names no kernel keeps the working-directory anchoring rather than failing boot */
    kernelConfiguration := configuration.Kernel()
    if nil == kernelConfiguration {
        return value, nil
    }

    return melodyconfig.AnchorPath(value, kernelConfiguration.ProjectDirectory()), nil
}

/* typedFlagValue answers the value of a flag the operator typed; a flag typed empty is not an answer, so the parameter behind it still is */
func typedFlagValue(commandContext *clicontract.CommandContext, flagName string) (string, bool) {
    if false == commandContext.IsSet(flagName) {
        return "", false
    }

    value := commandContext.String(flagName)

    return value, "" != value
}

func parameterValue(configuration configcontract.Configuration, parameterName string) (string, error) {
    if nil == configuration {
        return "", nil
    }

    parameter := configuration.Get(parameterName)
    if nil == parameter {
        return "", nil
    }

    return parameter.Text()
}

/* isHeartbeatAutoEnabled separates an unset opt-in from a malformed one, so a misspelt value is refused instead of generating a crontab without the liveness line the operator asked for. */
func isHeartbeatAutoEnabled(configuration configcontract.Configuration) (bool, error) {
    if nil == configuration {
        return false, nil
    }

    parameter := configuration.Get(ParameterHeartbeatEnabled)
    if nil == parameter {
        return false, nil
    }

    enabled, parameterBoolErr := melodyconfig.ParameterSwitch(parameter, KeyHeartbeatEnabled)
    if nil != parameterBoolErr {
        return false, exception.NewError(
            "cron: the heartbeat opt-in parameter does not hold a boolean",
            exceptioncontract.Context{
                "parameter": ParameterHeartbeatEnabled,
            },
            parameterBoolErr,
        )
    }

    return enabled.Value, nil
}

var _ clicontract.Command = (*GenerateCommand)(nil)

/* errorDetailsOf renders the failure's own context as the json envelope's details, an empty object rather than null when it carries none, so the field keeps its json type. */
func errorDetailsOf(runErr error) map[string]any {
    details := map[string]any{}

    var provider exceptioncontract.ContextProvider
    /* a typed-nil link in the chain satisfies As and passes a plain nil comparison, and Context() on the nil receiver would panic inside the report */
    if true == exception.ChainAs(runErr, &provider) && false == exception.IsNil(provider) {
        for key, value := range provider.Context() {
            details[key] = value
        }
    }

    return details
}

/* errorCauseOf answers the failure's text with the whole chain beneath it, starting at the failure itself because the envelope's message is a fixed label and the failure's own sentence lives in the cause. */
func errorCauseOf(runErr error) *output.ErrorCause {
    causeChain := exception.BuildCauseChain(runErr, 8)
    if 0 == len(causeChain) {
        return nil
    }

    return output.NewErrorCause(causeChain[0], map[string]any{"chain": causeChain})
}
