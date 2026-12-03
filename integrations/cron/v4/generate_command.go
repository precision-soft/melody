package cron

import (
    "bytes"
    "errors"
    "fmt"
    "io"
    "os"
    "os/user"
    "path/filepath"
    "slices"
    "sort"
    "strconv"
    "strings"
    "time"

    melodycli "github.com/precision-soft/melody/v4/cli"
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
    /* DirectoryMode is the permission of every directory the generator creates: the destination's parents, the logs directory and a LogFileName's subdirectory. DefaultGeneratorDirectoryMode when left out, since system cron reads the destination and every entry's user enters the logs directory; permission bits only, the owner's read, write and search required, refused at registration naming the field. A creation mode: the umask narrows it and an existing directory keeps its own. */
    DirectoryMode os.FileMode

    /* LogsDirectoryCheckDisabled skips the judgement a generator running as root makes of the logs directory before writing, for a host whose mode bits misjudge the entries' users: network accounts, or a directory the deployment hands over after the run. */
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
    return "Generate the crontab file from the cron Configuration registry"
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
            Usage: "if set, a 'touch <path>' entry runs every minute as the default user; overrides the melody.cron.heartbeat_path parameter and the melody.cron.heartbeat.enabled opt-in (which auto-derives <logs-directory>/heartbeat.crontab when neither is set)",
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

    /* the report is a defer so that no failure path leaves the run without a document: the cli silences the command's own error line under --format=json, so an early return would hand a consumer an empty stream */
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

    entries, collectErr := instance.collectScheduledEntries(options)
    if nil != collectErr {
        return collectErr
    }

    for _, unowned := range options.logDirectoryOwnership.unowned {
        warnings = append(warnings, reportWarning{
            code:    LogDirectoryOwnerUnknownWarningCode,
            message: unowned.warningMessage(),
        })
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

    absoluteOutputPath, outputPathAbsErr := filepath.Abs(outputPath)
    if nil != outputPathAbsErr {
        return nil, exception.NewError(
            "cron: could not resolve absolute path for output",
            exceptioncontract.Context{"path": outputPath},
            outputPathAbsErr,
        )
    }
    options.outputPath = absoluteOutputPath

    logsDirectory, logsDirectoryErr := resolveDefaultPath(commandContext, configuration, LogsDirectoryFlagName, ParameterLogsDirectory)
    if nil != logsDirectoryErr {
        return nil, logsDirectoryErr
    }

    if "" != logsDirectory {
        absoluteLogsDirectory, logsDirectoryAbsErr := filepath.Abs(logsDirectory)
        if nil != logsDirectoryAbsErr {
            return nil, exception.NewError(
                "cron: could not resolve absolute path for logs directory",
                exceptioncontract.Context{"path": logsDirectory},
                logsDirectoryAbsErr,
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

    if "" == heartbeatPath && "" != logsDirectory {
        autoEnabled, autoEnabledErr := isHeartbeatAutoEnabled(configuration)
        if nil != autoEnabledErr {
            return nil, autoEnabledErr
        }

        /* a malformed heartbeat opt-in fails under every template, while the derived path stays crontab-only so the k8s template never arms the dropped-heartbeat warning on a setting nobody made */
        if true == autoEnabled && false == isK8s {
            heartbeatPath = filepath.Join(logsDirectory, "heartbeat.crontab")
        }
    }
    if "" != heartbeatPath {
        absoluteHeartbeatPath, heartbeatPathAbsErr := filepath.Abs(heartbeatPath)
        if nil != heartbeatPathAbsErr {
            return nil, exception.NewError(
                "cron: could not resolve absolute path for heartbeat path",
                exceptioncontract.Context{"path": heartbeatPath},
                heartbeatPathAbsErr,
            )
        }
        heartbeatPath = absoluteHeartbeatPath
    }
    options.heartbeatPath = heartbeatPath

    options.heartbeatCommand = commandContext.StringSlice(HeartbeatCommandFlagName)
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
    options.logDirectoryOwnership = &logDirectoryOwnership{rendersUserColumn: options.template.RendersUserColumn()}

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

/* writeDestinations answers what it wrote, what there was to say about an empty run and what stopped it, and leaves the report to the caller's defer: destinations are written one by one with no rollback, so the writes before a failure tell the consumer what a partial run left on disk. */
func (instance *GenerateCommand) writeDestinations(
    options *runOptions,
    entries []Entry,
) ([]destinationWrite, []string, string, error) {
    /* the k8s namespace is a single global option, so resource-name collisions span every destination file; catch them across the whole set before any manifest is rendered or written */
    if true == options.rendersK8s() {
        if uniqueErr := ensureK8sNamesUnique(entries); nil != uniqueErr {
            return nil, nil, "", uniqueErr
        }
    }

    entriesByDestination, groupErr := groupEntriesByDestination(entries, options.outputPath)
    if nil != groupErr {
        return nil, nil, "", groupErr
    }

    /* an empty configuration still sweeps, since every destination an earlier configuration wrote is then stale; it stays a success */
    if 0 == len(entriesByDestination) && false == options.heartbeatEnabled {
        pruned, pruneErr := pruneStaleDestinations(options, nil)

        return nil, pruned, "the cron Configuration is empty and no --heartbeat-path or --heartbeat-command was provided; nothing to write", pruneErr
    }

    if 0 == len(entriesByDestination) && true == options.heartbeatEnabled {
        /* the k8s template renders no heartbeat, so an empty configuration leaves nothing to render, but the sweep still runs */
        if true == options.rendersK8s() {
            pruned, pruneErr := pruneStaleDestinations(options, nil)

            return nil, pruned, "the cron Configuration is empty and the k8s template does not emit heartbeat CronJobs; nothing to write", pruneErr
        }

        entriesByDestination[options.outputPath] = nil
    }

    destinationPaths := make([]string, 0, len(entriesByDestination))
    for destination := range entriesByDestination {
        destinationPaths = append(destinationPaths, destination)
    }
    sort.Strings(destinationPaths)

    /* the k8s template ignores heartbeat options, so the requested heartbeat destinations are dropped for it rather than resolved against the written destinations and refused */
    heartbeatRequested := options.heartbeatRequested
    if true == options.rendersK8s() {
        heartbeatRequested = nil
    }

    heartbeatDestinations, heartbeatDestinationsErr := resolveHeartbeatDestinations(
        heartbeatRequested,
        options.outputPath,
        destinationPaths,
    )
    if nil != heartbeatDestinationsErr {
        return nil, nil, "", heartbeatDestinationsErr
    }

    writes := make([]destinationWrite, 0, len(destinationPaths))
    for _, destination := range destinationPaths {
        destinationEntries := entriesByDestination[destination]

        renderOptions := RenderOptions{
            Image:           options.image,
            Namespace:       options.namespace,
            RestartPolicy:   options.restartPolicy,
            ApplicationName: options.applicationName,
        }
        if true == options.heartbeatEnabled && true == heartbeatDestinations[destination] {
            renderOptions.HeartbeatUser = options.defaultUserName
            renderOptions.HeartbeatPath = options.heartbeatPath
            renderOptions.HeartbeatCommand = options.heartbeatCommand
        }

        content, renderErr := options.template.Render(destinationEntries, renderOptions)
        if nil != renderErr {
            return writes, nil, "", exception.NewError(
                fmt.Sprintf("cron: could not render %s content for %s: %s", options.template.Name(), destination, renderErr.Error()),
                exceptioncontract.Context{
                    "template":    options.template.Name(),
                    "destination": destination,
                },
                renderErr,
            )
        }

        if mkdirErr := os.MkdirAll(filepath.Dir(destination), options.directoryMode); nil != mkdirErr {
            return writes, nil, "", exception.NewError(
                "cron: could not create the output directory",
                exceptioncontract.Context{"directory": filepath.Dir(destination)},
                mkdirErr,
            )
        }

        if writeErr := atomicWriteFile(destination, []byte(content), 0o644); nil != writeErr {
            return writes, nil, "", writeErr
        }

        writes = append(writes, destinationWrite{
            Destination:   destination,
            Entries:       len(destinationEntries),
            HeartbeatOnly: 0 == len(destinationEntries) && true == options.heartbeatEnabled,
        })
    }

    pruned, pruneErr := pruneStaleDestinations(options, writes)

    return writes, pruned, "", pruneErr
}

/* pruneStaleDestinations empties the destinations this generator wrote earlier that this run does not produce, so a retired or moved entry does not keep running under crond. Because emptying is irreversible it is opt-in, reads only the output directory without recursing or following an absolute destination, and empties only a file whose leading lines carry, as an exact line, the ownership line of the template generating now for this application; a run with no application name cannot sweep. Emptying renders the template with no entries, so the file keeps its header and marker and stays recognisable to the next run. */
func pruneStaleDestinations(options *runOptions, writes []destinationWrite) ([]string, error) {
    if false == options.prune {
        return nil, nil
    }

    /* without a name no line separates this application's destinations from another's, so the sweep is refused before the directory is read */
    if "" == options.applicationName {
        return nil, exception.NewError(
            "cron: --prune needs the name the application runs under to tell its own destinations from another application's, and the cli configuration carries none",
            exceptioncontract.Context{"flag": PruneFlagName},
            nil,
        )
    }

    marker := options.template.OwnershipMarker(options.applicationName)
    if "" == strings.TrimSpace(marker) {
        return nil, nil
    }

    /* the sweep runs only on a line that names this application: a custom dialect that ignores the name answers a line another application may write as well, so for it the destination is written and the sweep is refused, naming the line */
    if false == strings.HasSuffix(marker, " for "+options.applicationName) {
        return nil, exception.NewError(
            "cron: --prune sweeps only on an ownership line that names this application, and the template's line does not; give the dialect a line ending in \" for \" and the application's cli name, or generate without --prune",
            exceptioncontract.Context{"flag": PruneFlagName, "ownershipMarker": marker, "application": options.applicationName},
            nil,
        )
    }

    written := make(map[string]bool, len(writes))
    for _, write := range writes {
        written[write.Destination] = true
    }

    outputDirectory := filepath.Dir(options.outputPath)

    directoryEntries, readDirErr := os.ReadDir(outputDirectory)
    if nil != readDirErr {
        return nil, exception.NewError(
            "cron: could not read the output directory to prune it",
            exceptioncontract.Context{"directory": outputDirectory},
            readDirErr,
        )
    }

    emptyContent, renderErr := options.template.Render(nil, RenderOptions{ApplicationName: options.applicationName})
    if nil != renderErr {
        return nil, exception.NewError(
            fmt.Sprintf("cron: could not render the empty %s content used to prune", options.template.Name()),
            exceptioncontract.Context{"template": options.template.Name()},
            renderErr,
        )
    }

    pruned := make([]string, 0)

    for _, directoryEntry := range directoryEntries {
        /* only a regular file is a candidate: opening a fifo with no writer blocks forever, and a device, socket or symlink is not something this generator wrote */
        if false == directoryEntry.Type().IsRegular() {
            continue
        }

        candidate := filepath.Join(outputDirectory, directoryEntry.Name())
        if true == written[candidate] {
            continue
        }

        /* a temporary file a generator writes beside its destination carries the marker too; a young one may belong to a run still in flight, which would rename the emptied file over its live destination */
        if true == isGeneratorTemporaryFile(directoryEntry.Name()) {
            info, infoErr := directoryEntry.Info()
            if nil != infoErr || time.Since(info.ModTime()) < pruneTemporaryFileGrace {
                continue
            }
        }

        owned, ownershipErr := fileCarriesOwnershipMarker(candidate, marker)
        if nil != ownershipErr {
            return pruned, ownershipErr
        }

        if false == owned {
            continue
        }

        if writeErr := atomicWriteFile(candidate, []byte(emptyContent), 0o644); nil != writeErr {
            return pruned, writeErr
        }

        pruned = append(pruned, candidate)
    }

    return pruned, nil
}

/* pruneTemporaryFileGrace is how old a generator's temporary file must be before a prune treats it as a leftover: a run writes and renames within seconds, so one younger than this may still be in flight */
const pruneTemporaryFileGrace = 5 * time.Minute

/* isGeneratorTemporaryFile answers whether a name is one atomicWriteFile creates beside a destination */
func isGeneratorTemporaryFile(name string) bool {
    return true == strings.HasPrefix(name, ".melody-cron-") && true == strings.HasSuffix(name, ".tmp")
}

/* ownershipMarkerReadLimit bounds what is read to decide ownership: the marker rides in the header block every rendered destination opens with, and a file large enough to push it past this is not one this generator wrote. */
const ownershipMarkerReadLimit = 8 * 1024

/* ownershipMarkerLineLimit bounds where in that head the marker may stand: every builtin template renders it inside the leading comment block, so a file that merely quotes the marker further down is not emptied. */
const ownershipMarkerLineLimit = 10

/* fileCarriesOwnershipMarker recognises ownership by an exact marker line among the file's leading lines. Exactness keeps apart a marker that extends another, a custom dialect suffixing the builtin marker, one application's line and another's, and the bare prefix of a line that names no application. */
func fileCarriesOwnershipMarker(path string, marker string) (bool, error) {
    fileInstance, openErr := os.Open(path)
    if nil != openErr {
        return false, exception.NewError(
            "cron: could not read a candidate destination while pruning",
            exceptioncontract.Context{"destination": path},
            openErr,
        )
    }
    defer fileInstance.Close()

    head := make([]byte, ownershipMarkerReadLimit)

    read, readErr := io.ReadFull(fileInstance, head)
    if nil != readErr && io.ErrUnexpectedEOF != readErr && io.EOF != readErr {
        return false, exception.NewError(
            "cron: could not read a candidate destination while pruning",
            exceptioncontract.Context{"destination": path},
            readErr,
        )
    }

    remaining := head[:read]
    for lineIndex := 0; lineIndex < ownershipMarkerLineLimit; lineIndex++ {
        line, rest, _ := bytes.Cut(remaining, []byte("\n"))
        if marker == string(bytes.TrimSpace(line)) {
            return true, nil
        }

        if 0 == len(rest) {
            break
        }

        remaining = rest
    }

    return false, nil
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

/* atomicWriteFile writes the content to a temporary file beside the destination and renames it into place, removing the temporary file on every failure it sees. The mode applies to a new destination; an existing one keeps its permission bits, without setuid, setgid and sticky, so a crontab narrowed to 0600 is not widened. A process killed before the rename leaves the temporary file carrying the ownership marker, which a later --prune empties and reports. */
func atomicWriteFile(destination string, content []byte, mode os.FileMode) error {
    /* the temp name does not carry the destination's basename, which may fill the 255 bytes of a path component on its own */
    temporaryFile, createErr := os.CreateTemp(filepath.Dir(destination), ".melody-cron-*.tmp")
    if nil != createErr {
        return exception.NewError(
            "cron: could not create temporary file next to destination",
            exceptioncontract.Context{"destination": destination},
            createErr,
        )
    }

    temporaryPath := temporaryFile.Name()
    renamed := false
    defer func() {
        if false == renamed {
            _ = os.Remove(temporaryPath)
        }
    }()

    if _, writeErr := temporaryFile.Write(content); nil != writeErr {
        _ = temporaryFile.Close()
        return exception.NewError(
            "cron: could not write temporary file",
            exceptioncontract.Context{"path": temporaryPath},
            writeErr,
        )
    }

    if syncErr := temporaryFile.Sync(); nil != syncErr {
        _ = temporaryFile.Close()
        return exception.NewError(
            "cron: could not fsync temporary file",
            exceptioncontract.Context{"path": temporaryPath},
            syncErr,
        )
    }

    if closeErr := temporaryFile.Close(); nil != closeErr {
        return exception.NewError(
            "cron: could not close temporary file",
            exceptioncontract.Context{"path": temporaryPath},
            closeErr,
        )
    }

    /* the mode applied is the existing destination's own bits where it exists, the new-file mode otherwise; the refusal carries the one that was applied */
    appliedMode := destinationFileMode(destination, mode)
    if chmodErr := os.Chmod(temporaryPath, appliedMode); nil != chmodErr {
        return exception.NewError(
            "cron: could not chmod temporary file",
            exceptioncontract.Context{
                "path":        temporaryPath,
                "mode":        fmt.Sprintf("%#o", appliedMode),
                "newFileMode": fmt.Sprintf("%#o", mode),
            },
            chmodErr,
        )
    }

    if renameErr := os.Rename(temporaryPath, destination); nil != renameErr {
        return exception.NewError(
            "cron: could not rename temporary file over destination",
            exceptioncontract.Context{
                "source":      temporaryPath,
                "destination": destination,
            },
            renameErr,
        )
    }

    renamed = true

    if directorySyncErr := syncDirectory(filepath.Dir(destination)); nil != directorySyncErr {
        return directorySyncErr
    }

    return nil
}

/* destinationFileMode answers the permission bits the destination already carries, without setuid, setgid and sticky, or the caller's mode for a new file. */
func destinationFileMode(destination string, newFileMode os.FileMode) os.FileMode {
    info, statErr := os.Stat(destination)
    if nil != statErr {
        return newFileMode
    }

    return info.Mode().Perm()
}

func syncDirectory(path string) error {
    directory, openErr := os.Open(path)
    if nil != openErr {
        return exception.NewError(
            "cron: could not open destination directory for fsync",
            exceptioncontract.Context{"directory": path},
            openErr,
        )
    }

    syncErr := directory.Sync()
    closeErr := directory.Close()

    if nil != syncErr && nil != closeErr {
        return exception.NewError(
            "cron: fsync and close failed on destination directory",
            exceptioncontract.Context{"directory": path},
            errors.Join(syncErr, closeErr),
        )
    }

    if nil != syncErr {
        return exception.NewError(
            "cron: could not fsync destination directory",
            exceptioncontract.Context{"directory": path},
            syncErr,
        )
    }

    if nil != closeErr {
        return exception.NewError(
            "cron: could not close destination directory after fsync",
            exceptioncontract.Context{"directory": path},
            closeErr,
        )
    }

    return nil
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

func groupEntriesByDestination(entries []Entry, defaultDestination string) (map[string][]Entry, error) {
    grouped := make(map[string][]Entry)
    defaultDir := filepath.Dir(defaultDestination)

    for _, entry := range entries {
        destination, resolveErr := resolveEntryDestination(entry.DestinationFile, defaultDestination, defaultDir)
        if nil != resolveErr {
            return nil, resolveErr
        }

        grouped[destination] = append(grouped[destination], entry)
    }

    return grouped, nil
}

func resolveEntryDestination(entryDestination string, defaultDestination string, defaultDir string) (string, error) {
    if "" == entryDestination {
        return defaultDestination, nil
    }

    if true == filepath.IsAbs(entryDestination) {
        return filepath.Clean(entryDestination), nil
    }

    joined := filepath.Join(defaultDir, entryDestination)
    cleanedDir := filepath.Clean(defaultDir)

    if false == isWithinDirectory(joined, cleanedDir) {
        return "", exception.NewError(
            "cron: EntryConfig.DestinationFile escapes the default destination directory; use an absolute path if the destination must live elsewhere",
            exceptioncontract.Context{
                "destinationFile":  entryDestination,
                "resolvedPath":     joined,
                "defaultDirectory": cleanedDir,
            },
            ErrDestinationEscape,
        )
    }

    return joined, nil
}

/* isWithinDirectory answers on the cleaned names deliberately: it refuses a DestinationFile that walks out of dir(--out) with "..", while a symbolic link inside the directory is the operator's layout and is allowed, as an absolute path is. */
func isWithinDirectory(candidate string, parent string) bool {
    if candidate == parent {
        return true
    }

    parentWithSep := parent
    if false == strings.HasSuffix(parentWithSep, string(filepath.Separator)) {
        parentWithSep += string(filepath.Separator)
    }

    return strings.HasPrefix(candidate, parentWithSep)
}

func resolveHeartbeatDestinations(
    requested []string,
    outputPath string,
    destinationPaths []string,
) (map[string]bool, error) {
    selected := make(map[string]bool, len(destinationPaths))

    if 0 == len(requested) {
        for _, destination := range destinationPaths {
            selected[destination] = true
        }

        return selected, nil
    }

    destinationSet := make(map[string]bool, len(destinationPaths))
    for _, destination := range destinationPaths {
        destinationSet[destination] = true
    }

    defaultDir := filepath.Dir(outputPath)

    for _, value := range requested {
        if heartbeatDestinationDefault == value {
            if false == destinationSet[outputPath] {
                return nil, exception.NewError(
                    "cron: --heartbeat-destination=default requested but the default destination has no entries and would not be written",
                    exceptioncontract.Context{"defaultDestination": outputPath},
                    ErrHeartbeatDestinationDefaultMissing,
                )
            }

            selected[outputPath] = true
            continue
        }

        candidate := value
        if false == filepath.IsAbs(candidate) {
            candidate = filepath.Join(defaultDir, candidate)
        } else {
            candidate = filepath.Clean(candidate)
        }

        if false == destinationSet[candidate] {
            return nil, exception.NewError(
                fmt.Sprintf("cron: --%s=%q resolves to %q, which is not among the destinations being written (%s)", HeartbeatDestinationFlagName, value, candidate, strings.Join(destinationPaths, ", ")),
                exceptioncontract.Context{
                    "requested":         value,
                    "resolved":          candidate,
                    "validDestinations": destinationPaths,
                },
                ErrHeartbeatDestinationUnmatched,
            )
        }

        selected[candidate] = true
    }

    return selected, nil
}

func expandEntriesForCommand(
    commandName string,
    config *EntryConfig,
    binary string,
    defaultUserName string,
    logsDirectory string,
    requiresLogPath bool,
    ownership *logDirectoryOwnership,
    directoryMode os.FileMode,
) ([]Entry, error) {
    user := config.User
    if "" == user {
        user = defaultUserName
    }

    instances, instancesErr := resolveEntryInstances(commandName, config.Instances)
    if nil != instancesErr {
        return nil, instancesErr
    }

    /* a user column runs the entry as that user, so the log directories created for it are that user's */
    logDirectoryOwner := ""
    if nil != ownership && true == ownership.rendersUserColumn {
        logDirectoryOwner = user
    }

    entries := make([]Entry, 0, instances)
    for index := 1; index <= instances; index++ {
        logPath, unownedDirectory, logPathErr := resolveEntryLogPath(commandName, config, logsDirectory, instances, index, requiresLogPath, logDirectoryOwner, directoryMode)
        if nil != logPathErr {
            return nil, logPathErr
        }

        if "" != unownedDirectory && nil != ownership {
            ownership.unowned = append(ownership.unowned, unownedLogDirectory{command: commandName, directory: unownedDirectory, user: logDirectoryOwner})
        }

        /* every entry carries its own schedule copy: Render is userland and Schedule.Defaults mutates in place, so a template calling it would otherwise rewrite the schedule of every sibling entry */
        entry := Entry{
            Name:            commandName,
            User:            user,
            Schedule:        copySchedule(config.Schedule),
            Command:         config.Command,
            LogPath:         logPath,
            DestinationFile: config.DestinationFile,
            InstanceIndex:   index,
            InstanceCount:   instances,
        }

        if 0 == len(config.Command) {
            arguments := []string{commandName}
            if 1 < instances {
                arguments = append(arguments,
                    fmt.Sprintf("--%s=%d", melodycli.MaxInstancesFlagName, instances),
                    fmt.Sprintf("--%s=%d", melodycli.InstanceIndexFlagName, index),
                )
            }

            /* the entry's own arguments come after the instance flags, so the manifest line runs the command line the in-process runner hands the child */
            arguments = append(arguments, config.Arguments...)

            entry.Binary = binary
            entry.Arguments = arguments
        }

        entries = append(entries, entry)
    }

    return entries, nil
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
    joined, joinErr := entryLogPath(commandName, config, logsDirectory, instances, index, requiresLogPath)
    if nil != joinErr || "" == joined {
        return "", "", joinErr
    }

    cleanedLogsDirectory := filepath.Clean(logsDirectory)

    /* a LogFileName with a subdirectory stays within the logs directory but nothing else creates that subdirectory, and under system cron the shell aborts the command when the >> redirection cannot create its file */
    missingDirectories := missingDirectoriesBelow(filepath.Dir(joined), cleanedLogsDirectory)

    if mkdirErr := os.MkdirAll(filepath.Dir(joined), directoryMode); nil != mkdirErr {
        return "", "", exception.NewError(
            "cron: could not create the log file directory",
            exceptioncontract.Context{
                "command":   commandName,
                "directory": filepath.Dir(joined),
            },
            mkdirErr,
        )
    }

    unownedDirectory, chownErr := chownCreatedLogDirectories(commandName, missingDirectories, logDirectoryOwner)
    if nil != chownErr {
        return "", "", chownErr
    }

    return joined, unownedDirectory, nil
}

/* entryLogPath answers the log file an entry instance writes, creating nothing; "" for an entry that writes none */
func entryLogPath(
    commandName string,
    config *EntryConfig,
    logsDirectory string,
    instances int,
    index int,
    requiresLogPath bool,
) (string, error) {
    if true == config.LogDisabled {
        return "", nil
    }

    /* the active template does not redirect output to a log file (k8s), so there is no log path to resolve and no logs-directory to demand */
    if false == requiresLogPath {
        return "", nil
    }

    if "" == logsDirectory {
        return "", exception.NewError(
            "cron: command wants log redirection but no logs directory is configured; set --logs-directory, set the MELODY_CRON_LOGS_DIRECTORY key, or set EntryConfig.LogDisabled=true",
            exceptioncontract.Context{
                "command":   commandName,
                "flag":      LogsDirectoryFlagName,
                "parameter": ParameterLogsDirectory,
            },
            ErrNoLogsDirectory,
        )
    }

    logFileName := config.LogFileName
    if "" == logFileName {
        if true == config.LogFileNameRaw {
            logFileName = rawLogFileName(commandName) + ".log"
        } else {
            logFileName = sanitizeLogFileName(commandName) + ".log"
        }
    }

    if 1 < instances {
        /* the extension is cut from the file's own name, so a dotted subdirectory is kept whole and the instances share it */
        base, extension := splitLogFileExtension(filepath.Base(logFileName))
        logFileName = filepath.Join(filepath.Dir(logFileName), fmt.Sprintf("%s-%d%s", base, index, extension))
    }

    joined := filepath.Join(logsDirectory, logFileName)
    cleanedLogsDirectory := filepath.Clean(logsDirectory)

    if false == isWithinDirectory(joined, cleanedLogsDirectory) {
        return "", exception.NewError(
            "cron: EntryConfig.LogFileName resolves to a path that escapes the logs directory; use a file name that stays within the logs directory",
            exceptioncontract.Context{
                "command":       commandName,
                "logFileName":   config.LogFileName,
                "resolvedPath":  joined,
                "logsDirectory": cleanedLogsDirectory,
            },
            ErrDestinationEscape,
        )
    }

    return joined, nil
}

/* logDirectoryOwnership is what a run knows of the owners of the log directories it creates: whether its template runs every entry as a user, and the directories it left root's for a user the host does not know */
type logDirectoryOwnership struct {
    rendersUserColumn bool
    unowned           []unownedLogDirectory
}

type unownedLogDirectory struct {
    command   string
    directory string
    user      string
}

/* warningMessage says what the run left behind and what follows from it */
func (instance unownedLogDirectory) warningMessage() string {
    return fmt.Sprintf("cron: the log directory %s created for %q stays owned by root: its user %q is not known on this host, so under system cron the entry may not be able to create its log file there; create the directory for that user on the host that runs it", instance.directory, instance.command, instance.user)
}

/* missingDirectoriesBelow answers the directories from directory up to, not including, root that do not exist yet, the shallowest first */
func missingDirectoriesBelow(directory string, root string) []string {
    missing := make([]string, 0)

    for current := filepath.Clean(directory); current != root && true == isWithinDirectory(current, root); current = filepath.Dir(current) {
        if _, statErr := os.Stat(current); nil == statErr {
            break
        }

        missing = append([]string{current}, missing...)
    }

    return missing
}

/* the doors chownCreatedLogDirectories reads the process and the system through, so a pin drives it without running as root */
var (
    logDirectoryEffectiveUserId = os.Geteuid
    logDirectoryLookupUser      = user.Lookup
    logDirectoryChown           = os.Chown
)

/* chownCreatedLogDirectories hands the log directories a run created for an entry to the user the entry runs as: a generator running as root creates them as root, and the entry's shell, running as its user, could not create its log file in them, which under system cron aborts the command. Nothing is done when the generator is not root, which cannot give a directory away, or when the entry renders no user. A user the generating host does not know, the ordinary case of a build host generating for the hosts that run the entries, leaves the directories root's and answers the shallowest of them, which the run reports as a warning; a chown that fails is refused. */
func chownCreatedLogDirectories(commandName string, directories []string, owner string) (unownedDirectory string, err error) {
    if 0 == len(directories) || "" == owner || 0 != logDirectoryEffectiveUserId() {
        return "", nil
    }

    ownerAccount, lookupErr := logDirectoryLookupUser(owner)
    if nil != lookupErr {
        return directories[0], nil
    }

    userId, userIdErr := strconv.Atoi(ownerAccount.Uid)
    groupId, groupIdErr := strconv.Atoi(ownerAccount.Gid)
    if nil != userIdErr || nil != groupIdErr {
        return "", exception.NewError(
            "cron: the log directory created for the entry cannot be handed to its user, whose ids are not numeric",
            exceptioncontract.Context{
                "command":   commandName,
                "directory": directories[0],
                "user":      owner,
            },
            errors.Join(userIdErr, groupIdErr),
        )
    }

    for _, directory := range directories {
        if chownErr := logDirectoryChown(directory, userId, groupId); nil != chownErr {
            return "", exception.NewError(
                "cron: could not hand the log directory created for the entry to its user",
                exceptioncontract.Context{
                    "command":   commandName,
                    "directory": directory,
                    "user":      owner,
                },
                chownErr,
            )
        }
    }

    return "", nil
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
    if true == isNilInterface(cliConfiguration) {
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

    return anchorConfiguredPath(value, configuration), nil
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

/* anchorConfiguredPath carries locally the rule application/bootstrap.go applies to every other runtime path, which is unexported and in another module. A configuration that names no project directory keeps the working-directory anchoring rather than failing boot. */
func anchorConfiguredPath(value string, configuration configcontract.Configuration) string {
    if "" == value {
        return value
    }

    if true == filepath.IsAbs(value) {
        return value
    }

    kernelConfiguration := configuration.Kernel()
    if nil == kernelConfiguration {
        return value
    }

    projectDirectory := kernelConfiguration.ProjectDirectory()
    if "" == projectDirectory {
        return value
    }

    return filepath.Join(projectDirectory, value)
}

/* isHeartbeatAutoEnabled separates an unset opt-in from a malformed one, so a misspelt value is refused instead of generating a crontab without the liveness line the operator asked for. */
func isHeartbeatAutoEnabled(configuration configcontract.Configuration) (bool, error) {
    if nil == configuration {
        return false, nil
    }

    parameter := configuration.Get(ParameterHeartbeatAutoEnabled)
    if nil == parameter {
        return false, nil
    }

    enabled, parameterBoolErr := melodyconfig.ParameterSwitch(parameter, KeyHeartbeatEnabled)
    if nil != parameterBoolErr {
        return false, exception.NewError(
            "cron: the heartbeat opt-in parameter does not hold a boolean",
            exceptioncontract.Context{
                "parameter": ParameterHeartbeatAutoEnabled,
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
    if true == exception.ChainAs(runErr, &provider) && false == isNilInterface(provider) {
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

/* createTheLogsRoot creates the logs directory before anything is rendered, since under system cron a shell whose redirection cannot create its file aborts the command, once the entries are known: a generator running as root refuses, before creating anything, a root its entries' users could not use, since the root it would create is root's and nothing hands it over. Only a template that runs every entry as a user is judged, and GeneratorConfig.LogsDirectoryCheckDisabled skips the judgement. */
func createTheLogsRoot(scheduledCommands []*ScheduledCommand, options *runOptions, requiresLogPath bool) error {
    root := options.logsDirectory
    if "" == root {
        return nil
    }

    if false == options.logsDirectoryCheckOff && 0 == logDirectoryEffectiveUserId() && true == requiresLogPath && true == options.logDirectoryOwnership.rendersUserColumn {
        if refusalErr := judgeTheLogsRoot(root, logsRootWriters(root, scheduledCommands, options, requiresLogPath), options.directoryMode&^logDirectoryUmask()); nil != refusalErr {
            return refusalErr
        }
    }

    /* creating it is idempotent, so a run that fails later leaves it behind */
    if mkdirErr := os.MkdirAll(root, options.directoryMode); nil != mkdirErr {
        return exception.NewError(
            "cron: could not create the logs directory",
            exceptioncontract.Context{"directory": root},
            mkdirErr,
        )
    }

    return nil
}

/* logsRootWriter is one user's use of the logs root: the files it writes directly in it, whether one of its entries logs in a subdirectory, which needs search on the root, and the commands behind both */
type logsRootWriter struct {
    user          string
    directFiles   []string
    throughRoot   bool
    commands      []string
}

/* logsRootWriters answers, sorted by user, the users other than root an entry runs as and what they need of the root; the heartbeat, a file the default user touches, counts as a direct writer when it sits in the root; an entry the expansion will refuse is left to that refusal */
func logsRootWriters(root string, scheduledCommands []*ScheduledCommand, options *runOptions, requiresLogPath bool) []logsRootWriter {
    cleanedRoot := filepath.Clean(root)
    byUser := map[string]*logsRootWriter{}

    record := func(entryUser string, commandName string, path string) {
        if "" == entryUser || "root" == entryUser || false == isWithinDirectory(path, cleanedRoot) {
            return
        }

        writer, known := byUser[entryUser]
        if false == known {
            writer = &logsRootWriter{user: entryUser}
            byUser[entryUser] = writer
        }

        if cleanedRoot == filepath.Dir(path) {
            writer.directFiles = append(writer.directFiles, path)
        } else {
            writer.throughRoot = true
        }

        if false == slices.Contains(writer.commands, commandName) {
            writer.commands = append(writer.commands, commandName)
        }
    }

    for _, scheduled := range scheduledCommands {
        config := scheduled.Config

        entryUser := config.User
        if "" == entryUser {
            entryUser = options.defaultUserName
        }

        instances, instancesErr := resolveEntryInstances(scheduled.CommandName, config.Instances)
        if nil != instancesErr {
            continue
        }

        for index := 1; index <= instances; index++ {
            logPath, logPathErr := entryLogPath(scheduled.CommandName, &config, root, instances, index, requiresLogPath)
            if nil == logPathErr && "" != logPath {
                record(entryUser, scheduled.CommandName, logPath)
            }
        }
    }

    if true == options.heartbeatEnabled && "" != options.heartbeatPath {
        record(options.defaultUserName, "heartbeat", options.heartbeatPath)
    }

    writers := make([]logsRootWriter, 0, len(byUser))
    for _, writer := range byUser {
        sort.Strings(writer.commands)
        writers = append(writers, *writer)
    }
    sort.Slice(writers, func(left int, right int) bool { return writers[left].user < writers[right].user })

    return writers
}

/* the doors judgeTheLogsRoot reads the directory, a user's groups and an access control list through, so a pin drives it without running as root */
var (
    logDirectoryStat                 = os.Stat
    logDirectoryGroupIds             = func(account *user.User) ([]string, error) { return account.GroupIds() }
    logDirectoryHasAccessControlList = hasAccessControlList
    logDirectoryUmask                = processUmask
)

/* processUmask reads the umask from /proc/self/status, since setting it to read it races every file the process creates meanwhile; where it cannot be read it answers none, judging the mode as configured. */
func processUmask() os.FileMode {
    status, readErr := os.ReadFile("/proc/self/status")
    if nil != readErr {
        return 0
    }

    for _, line := range strings.Split(string(status), "\n") {
        value, found := strings.CutPrefix(line, "Umask:")
        if false == found {
            continue
        }

        umask, parseErr := strconv.ParseUint(strings.TrimSpace(value), 8, 32)
        if nil != parseErr {
            return 0
        }

        return os.FileMode(umask).Perm()
    }

    return 0
}

const (
    accessWrite  = 0o2
    accessSearch = 0o1
)

/* judgeTheLogsRoot refuses a root a user an entry runs as could not use: a missing one, which root would create as its own under createMode, for a user that writes a file directly in it or that logs in a subdirectory and could not enter it; an existing one that user cannot write and enter, or, for a user logging in a subdirectory, cannot enter. A user the host does not know, uid 0 under any name, a user whose groups cannot be read and a directory carrying an access control list are not judged, since its mode bits do not tell; a direct writer whose log file exists already is judged on that file. */
func judgeTheLogsRoot(root string, writers []logsRootWriter, createMode os.FileMode) error {
    known := make([]logsRootWriter, 0, len(writers))
    accounts := map[string]*user.User{}
    for _, writer := range writers {
        account, lookupErr := logDirectoryLookupUser(writer.user)
        if nil != lookupErr || "0" == account.Uid {
            continue
        }

        accounts[writer.user] = account
        known = append(known, writer)
    }

    if 0 == len(known) {
        return nil
    }

    information, statErr := logDirectoryStat(root)
    if nil != statErr {
        if false == errors.Is(statErr, os.ErrNotExist) {
            return exception.NewError("cron: could not read the logs directory "+root, exceptioncontract.Context{"directory": root}, statErr)
        }

        missingUsers, missingCommands := make([]string, 0), make([]string, 0)
        unenterableUsers, unenterableCommands := make([]string, 0), make([]string, 0)
        for _, writer := range known {
            if 0 < len(writer.directFiles) {
                missingUsers = append(missingUsers, writer.user)
                missingCommands = append(missingCommands, writer.commands...)

                continue
            }

            if false == writer.throughRoot {
                continue
            }

            groups, groupsKnown := accountGroups(accounts[writer.user])
            if true == groupsKnown && false == holdsAccess(createMode, "0", "0", accounts[writer.user], groups, accessSearch) {
                unenterableUsers = append(unenterableUsers, writer.user)
                unenterableCommands = append(unenterableCommands, writer.commands...)
            }
        }

        if 0 == len(missingUsers) {
            if 0 == len(unenterableUsers) {
                return nil
            }

            return logsRootRefusal("cron: the logs directory "+root+" does not exist, and created by a generator running as root it would be root's with the mode "+createMode.String()+", which "+strings.Join(unenterableUsers, ", ")+" could not enter to reach their log subdirectories; create it beforehand with an owner or a mode they can enter, or set GeneratorConfig.DirectoryMode to a mode granting others search", root, unenterableUsers, unenterableCommands, createMode.String())
        }

        return logsRootRefusal("cron: the logs directory "+root+" does not exist, and created by a generator running as root it would be root's, where "+strings.Join(missingUsers, ", ")+" write their log files directly; create it beforehand with an owner or a mode they can write, or give those entries log file names in directories of their own", root, missingUsers, missingCommands, "")
    }

    if false == information.IsDir() {
        return exception.NewError("cron: the logs directory "+root+" is not a directory", exceptioncontract.Context{"directory": root}, ErrLogsDirectoryNotWritable)
    }

    ownerUserId, ownerGroupId, ownerKnown := directoryOwner(information)
    if false == ownerKnown || true == logDirectoryHasAccessControlList(root) {
        return nil
    }

    blockedUsers, blockedCommands := make([]string, 0), make([]string, 0)
    for _, writer := range known {
        groups, groupsKnown := accountGroups(accounts[writer.user])
        if false == groupsKnown {
            continue
        }

        needed := os.FileMode(0)
        if 0 < len(writer.directFiles) && false == directFilesWritable(writer.directFiles, accounts[writer.user], groups) {
            needed = accessWrite | accessSearch
        }

        if 0 == needed && true == writer.throughRoot {
            needed = accessSearch
        }

        if 0 != needed && false == holdsAccess(information.Mode().Perm(), ownerUserId, ownerGroupId, accounts[writer.user], groups, needed) {
            blockedUsers = append(blockedUsers, writer.user)
            blockedCommands = append(blockedCommands, writer.commands...)
        }
    }

    if 0 == len(blockedUsers) {
        return nil
    }

    return logsRootRefusal("cron: the logs directory "+root+" ("+information.Mode().Perm().String()+") cannot be used by "+strings.Join(blockedUsers, ", ")+", who write their log files in it; give it an owner or a mode they can write and enter, or give those entries log file names in directories of their own", root, blockedUsers, blockedCommands, information.Mode().Perm().String())
}

func logsRootRefusal(message string, root string, users []string, commands []string, mode string) error {
    sort.Strings(commands)
    context := exceptioncontract.Context{"directory": root, "users": users, "commands": slices.Compact(commands)}
    if "" != mode {
        context["mode"] = mode
    }

    return exception.NewError(message, context, ErrLogsDirectoryNotWritable)
}

/* accountGroups answers the account's primary group and its supplementary ones, false when they cannot be read */
func accountGroups(account *user.User) ([]string, bool) {
    extraGroups, groupsErr := logDirectoryGroupIds(account)
    if nil != groupsErr {
        return nil, false
    }

    return append([]string{account.Gid}, extraGroups...), true
}

/* directFilesWritable answers whether every log file the user writes directly in the root exists already and can be appended to by it: the redirection then needs only search on the directory */
func directFilesWritable(paths []string, account *user.User, groups []string) bool {
    for _, path := range paths {
        information, statErr := logDirectoryStat(path)
        if nil != statErr || false == information.Mode().IsRegular() {
            return false
        }

        ownerUserId, ownerGroupId, ownerKnown := directoryOwner(information)
        if false == ownerKnown || false == holdsAccess(information.Mode().Perm(), ownerUserId, ownerGroupId, account, groups, accessWrite) {
            return false
        }
    }

    return true
}

/* holdsAccess answers whether the account holds the access bits on a file of the mode and owner, read from the one class it falls in: the owner's, else the owning group's among its groups, else the others' */
func holdsAccess(mode os.FileMode, ownerUserId string, ownerGroupId string, account *user.User, groups []string, needed os.FileMode) bool {
    if account.Uid == ownerUserId {
        return needed == (mode>>6)&needed
    }

    if true == slices.Contains(groups, ownerGroupId) {
        return needed == (mode>>3)&needed
    }

    return needed == mode&needed
}
