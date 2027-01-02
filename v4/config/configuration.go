package config

import (
    "regexp"
    "slices"
    "sort"
    "strings"
    "sync"
    "sync/atomic"

    configcontract "github.com/precision-soft/melody/v4/config/contract"
    "github.com/precision-soft/melody/v4/container"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/internal/configseam"
    "github.com/precision-soft/melody/v4/internal/legacyv3"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    serializercontract "github.com/precision-soft/melody/v4/serializer/contract"
)

var (
    /* a dot is admitted, so a dotted .env line, a key and not a parameter, stays readable through %env() */
    envPlaceholderPattern = regexp.MustCompile(`%env\(([A-Za-z_][A-Za-z0-9_.]*)\)%`)
)

/* ConfigurationConfig is what a configuration is built from beside its environment and project directory; a field left out is empty. */
type ConfigurationConfig struct {
    /* EnvironmentKeys are the application's declared keys, entered into the key table after the framework's and before the first resolve, owned by the application. */
    EnvironmentKeys []configcontract.EnvironmentKey

    /* ParameterOverrides are the application's parameter overrides, by parameter name: a kernel.* one applied at construction, any other held for the module that declares the key feeding it. */
    ParameterOverrides map[string]string

    /* HttpPublicUrl is the application's public base, read when MELODY_HTTP_PUBLIC_URL is unset. */
    HttpPublicUrl string

    /* Namespace is the application's namespace, ApplicationConfig.Namespace: KernelConfiguration.Namespace answers it when MELODY_NAMESPACE is unset and DefaultNamespace when both are empty, judged by ValidateNamespace and refused naming the field. */
    Namespace string

    /* SupportedFormatVersions is ApplicationConfig.SupportedFormatVersions: nil is the current version and the third major's, a version no translator reads or one declared twice is refused naming the field. */
    SupportedFormatVersions []serializercontract.FormatVersion

    /* SecretNamePatterns is ApplicationConfig.SecretNamePatterns: nil is DefaultSecretNamePatterns, an empty list marks nothing by name, and a malformed pattern is refused naming the field and its index. */
    SecretNamePatterns []string

    /* WeakSecretAdmitted is ApplicationConfig.WeakSecretAdmitted: outside development a missing MELODY_SECRET, or one under SecretMinimumBytes, is admitted rather than refused. */
    WeakSecretAdmitted bool
}

func NewConfiguration(
    environment *Environment,
    projectDirectory string,
    configurationConfig ConfigurationConfig,
) (*Configuration, error) {
    if nil == environment {
        return nil, exception.NewError("environment is required", nil, nil)
    }

    secretNamePatterns, secretNamePatternsErr := compileSecretNamePatterns(configurationConfig.SecretNamePatterns, "ApplicationConfig.SecretNamePatterns")
    if nil != secretNamePatternsErr {
        return nil, secretNamePatternsErr
    }

    logger := logging.EmergencyLogger()

    configuration := &Configuration{
        environment:   environment,
        parameters:    make(ParameterMap),
        logger:        logger,
        httpPublicUrl: configurationConfig.HttpPublicUrl,
        namespace:     configurationConfig.Namespace,

        supportedFormatVersions: configurationConfig.SupportedFormatVersions,
        secretNamePatterns:      secretNamePatterns,
        weakSecretAdmitted:      configurationConfig.WeakSecretAdmitted,
    }

    applyDefaultsErr := configuration.applyDefaults(projectDirectory)
    if nil != applyDefaultsErr {
        return nil, applyDefaultsErr
    }

    applyEnvironmentOverridesErr := configuration.applyEnvironmentOverrides()
    if nil != applyEnvironmentOverridesErr {
        return nil, applyEnvironmentOverridesErr
    }

    configuration.markRegisteredSecretNames()

    declareApplicationEnvironmentKeysErr := configuration.declareApplicationEnvironmentKeys(configurationConfig.EnvironmentKeys)
    if nil != declareApplicationEnvironmentKeysErr {
        return nil, declareApplicationEnvironmentKeysErr
    }

    applyParameterOverridesErr := configuration.applyParameterOverrides(configurationConfig.ParameterOverrides)
    if nil != applyParameterOverridesErr {
        return nil, applyParameterOverridesErr
    }

    resolvePlaceholdersErr := configuration.resolvePlaceholders()
    if nil != resolvePlaceholdersErr {
        return nil, resolvePlaceholdersErr
    }

    buildCliConfigurationErr := configuration.buildCliConfiguration()
    if nil != buildCliConfigurationErr {
        return nil, buildCliConfigurationErr
    }

    buildKernelConfigurationErr := configuration.buildKernelConfiguration()
    if nil != buildKernelConfigurationErr {
        return nil, buildKernelConfigurationErr
    }

    buildHttpConfigurationErr := configuration.buildHttpConfiguration()
    if nil != buildHttpConfigurationErr {
        return nil, buildHttpConfigurationErr
    }

    logger.Debug("configuration validated", nil)

    return configuration, nil
}

/* Configuration holds the environment, the parameters and the cli, kernel and http sections; after MarkServing a Resolve and a MarkPublic are refused. */
type Configuration struct {
    mutex       sync.RWMutex
    environment *Environment
    parameters  ParameterMap
    logger      loggingcontract.Logger
    cli         *cliConfiguration
    kernel      *kernelConfiguration
    http        *httpConfiguration

    httpPublicUrl string

    namespace string

    supportedFormatVersions []serializercontract.FormatVersion
    weakSecretAdmitted      bool

    resolved bool

    /* written and read under the write lock; the atomic is for lock-free readers, not the synchronization */
    serving atomic.Bool

    declaredEnvironmentKeys       map[string]declaredEnvironmentKey
    declaredEnvironmentParameters map[string]string

    secretEnvironmentKeys map[string]bool

    secretNamePatterns []secretNamePattern

    publicNames map[string]bool

    /* the seeds a rebuild of the marks starts from beside the patterns */
    explicitSecretParameters      map[string]bool
    explicitSecretEnvironmentKeys map[string]bool

    /* keyed by the retired spelling, holding the declared key that replaced it */
    declaredRetiredEnvironmentKeys map[string]string

    /* overrides of a parameter no key declared at construction feeds, by parameter name, consumed by the declaration of its key */
    pendingParameterOverrides map[string]string

    /* the environment keys already reported as asked for by a parameter's name */
    warnedEnvironmentKeys sync.Map
}

/* MarkServing ends the wiring phase: Resolve is refused from then on, and a parameter registered later resolves on registration. */
func (instance *Configuration) MarkServing(token configseam.Token) {
    if false == token.Valid() {
        exception.Panic(
            exception.NewError("configuration MarkServing is called by the framework only", nil, nil),
        )
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.serving.Store(true)
}

func (instance *Configuration) Cli() configcontract.CliConfiguration {
    return instance.cli
}

func (instance *Configuration) Kernel() configcontract.KernelConfiguration {
    return instance.kernel
}

func (instance *Configuration) Http() configcontract.HttpConfiguration {
    return instance.http
}

func (instance *Configuration) Parameters() ParameterMap {
    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    return internal.CopyStringMap[*Parameter](
        instance.parameters,
    )
}

func (instance *Configuration) projectDirectoryParameterValue() string {
    parameter := instance.Get(KernelProjectDirectory)
    if true == exception.IsNil(parameter) {
        return ""
    }

    projectDirectory, textErr := parameter.Text()
    if nil != textErr {
        return ""
    }

    return projectDirectory
}

func (instance *Configuration) Get(name string) configcontract.Parameter {
    instance.mutex.RLock()
    parameter := instance.getInternalParameter(name)
    instance.mutex.RUnlock()

    if nil == parameter {
        instance.warnEnvironmentKeyReadAsParameter(name)

        return nil
    }

    return parameter
}

/* a loaded key asked for as a parameter reads as "not configured", so the first such read of a key is told; the value never travels */
func (instance *Configuration) warnEnvironmentKeyReadAsParameter(name string) {
    if _, isLoaded := instance.EnvironmentValue(name); false == isLoaded {
        return
    }

    if _, isWarned := instance.warnedEnvironmentKeys.LoadOrStore(name, true); true == isWarned {
        return
    }

    context := loggingcontract.Context{
        "environmentKey": name,
    }

    if parameterName, isDeclared := instance.EnvironmentKeyParameter(name); true == isDeclared {
        context["parameterName"] = parameterName

        instance.logger.Warning(
            "a configuration parameter was asked for by the name of an environment key and answered nil; read the parameter the key feeds",
            context,
        )

        return
    }

    instance.logger.Warning(
        "a configuration parameter was asked for by the name of an environment key and answered nil; declare the key in ApplicationConfig.EnvironmentKeys and read the parameter it feeds, or register a parameter that reads it as %env(KEY)%",
        context,
    )
}

func (instance *Configuration) MustGet(name string) configcontract.Parameter {
    parameter := instance.Get(name)
    if true == exception.IsNil(parameter) {
        exception.Panic(
            exception.NewError(
                "parameter does not exist",
                exceptioncontract.Context{
                    "parameterName": name,
                },
                nil,
            ),
        )
    }

    return parameter
}

func (instance *Configuration) RegisterRuntime(name string, value any) {
    instance.registerRuntimeParameter(name, value, false)
}

/* RegisterRuntimeSecret registers a parameter holding a credential, redacted by the commands that render the configuration; the marking reaches the parameters whose template reads it, not the one it reads. */
func (instance *Configuration) RegisterRuntimeSecret(name string, value any) {
    instance.registerRuntimeParameter(name, value, true)
}

func (instance *Configuration) registerRuntimeParameter(name string, value any, isSecret bool) {
    if "" == strings.TrimSpace(name) {
        exception.Panic(
            exception.NewError("cannot register parameters with empty names", nil, nil),
        )
    }

    if name != strings.TrimSpace(name) {
        exception.Panic(
            exception.NewError(
                "cannot register parameters with surrounding whitespace in the name",
                exceptioncontract.Context{
                    "parameterName": name,
                },
                nil,
            ),
        )
    }

    if true == instance.isReserved(name) {
        exception.Panic(
            exception.NewError(
                "cannot register parameters with reserved prefix",
                exceptioncontract.Context{
                    "parameterName": name,
                },
                nil,
            ),
        )
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    /* not Get: Get takes the read lock and sync.RWMutex is not reentrant */
    existingParameter := instance.getInternalParameter(name)
    if nil != existingParameter {
        exception.Panic(
            exception.NewError(
                "duplicate parameter name when adding runtime parameter",
                exceptioncontract.Context{
                    "parameterName": name,
                },
                nil,
            ),
        )
    }

    parameter := newParameter("", value, value, false)
    parameter.name = name
    parameter.isSecret.Store(isSecret)

    /* published before the resolution, since the secret propagation reads this map, and removed again on failure */
    instance.parameters[name] = parameter

    if true == isSecret {
        instance.recordExplicitSecretParameterLocked(name)
    } else {
        instance.markParameterSecretByNameLocked(name)
    }

    if true == instance.resolved {
        stringValue, isString := value.(string)
        if true == isString {
            resolvedValue, resolveErr := instance.resolveTemplate(
                stringValue,
                name,
                make(map[string]bool),
                make(map[string]bool),
            )
            if nil != resolveErr {
                delete(instance.parameters, name)
                delete(instance.explicitSecretParameters, name)

                exception.Panic(
                    exception.NewError(
                        "could not resolve a runtime parameter registered after boot",
                        exceptioncontract.Context{
                            "parameterName": name,
                        },
                        resolveErr,
                    ),
                )
            }

            parameter.storeValue(resolvedValue)
        }
    } else if stringValue, isString := value.(string); true == isString && true == templateCarriesConstruct(stringValue) {
        /* deferred so a module reading it before the boot pass is refused rather than handed the raw template */
        parameter.deferred.Store(true)
    }
}

/* MarkSecret marks a registered parameter as holding a credential; an absent parameter is left alone. */
func (instance *Configuration) MarkSecret(name string) bool {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    parameter := instance.getInternalParameter(name)
    if nil == parameter {
        return false
    }

    parameter.isSecret.Store(true)
    instance.recordExplicitSecretParameterLocked(name)

    instance.propagateSecretMarkLocked(name)

    return true
}

/* a match inside doubled-percent escaped text over-marks, which errs toward redacting more */
func (instance *Configuration) propagateSecretMarkLocked(markedName string) {
    instance.propagateSecretMarksLocked(liveSecretMarks{configuration: instance}, []string{markedName}, nil)
}

func (instance *Configuration) propagateEnvironmentKeySecretMarkLocked(markedKey string) {
    instance.markEnvironmentKeySecretLocked(markedKey)
    instance.propagateSecretMarksLocked(liveSecretMarks{configuration: instance}, nil, []string{markedKey})
}

func (instance *Configuration) markEnvironmentKeySecretLocked(key string) bool {
    if true == instance.secretEnvironmentKeys[key] {
        return false
    }

    if nil == instance.secretEnvironmentKeys {
        instance.secretEnvironmentKeys = make(map[string]bool)
    }

    instance.secretEnvironmentKeys[key] = true

    return true
}

/* the marks a propagation writes: the live ones, or the set a rebuild computes before it swaps it in */
type secretMarks interface {
    isParameterMarked(name string) bool

    markParameter(name string)

    /* answers whether the key was not marked yet */
    markEnvironmentKey(key string) bool
}

type liveSecretMarks struct {
    configuration *Configuration
}

func (instance liveSecretMarks) isParameterMarked(name string) bool {
    parameter := instance.configuration.getInternalParameter(name)

    return nil != parameter && true == parameter.isSecret.Load()
}

func (instance liveSecretMarks) markParameter(name string) {
    if parameter := instance.configuration.getInternalParameter(name); nil != parameter {
        parameter.isSecret.Store(true)
    }
}

func (instance liveSecretMarks) markEnvironmentKey(key string) bool {
    return instance.configuration.markEnvironmentKeySecretLocked(key)
}

func (instance *Configuration) propagateSecretMarksLocked(marks secretMarks, markedParameters []string, markedKeys []string) {
    for 0 < len(markedParameters) || 0 < len(markedKeys) {
        if 0 < len(markedParameters) {
            currentName := markedParameters[0]
            markedParameters = markedParameters[1:]

            /* the parameter a declared key feeds, not overridden, holds the key's value, so the key's other readers carry it too */
            if feedingKey, isFed := instance.declaredEnvironmentParameters[currentName]; true == isFed && false == instance.isOverriddenLocked(currentName) {
                if true == marks.markEnvironmentKey(feedingKey) {
                    markedKeys = append(markedKeys, feedingKey)
                }
            }

            markedParameters = append(markedParameters, instance.markParametersReadingLocked(marks, currentName, false)...)

            for _, readingKey := range instance.environmentKeysReadingLocked(currentName, false) {
                if true == marks.markEnvironmentKey(readingKey) {
                    markedKeys = append(markedKeys, readingKey)
                }
            }

            continue
        }

        currentKey := markedKeys[0]
        markedKeys = markedKeys[1:]

        markedParameters = append(markedParameters, instance.markParametersReadingLocked(marks, currentKey, true)...)

        readingKeys := instance.environmentKeysReadingLocked(currentKey, true)

        /* a .env value assembled from ${NAME} carries NAME's credential although no template names it */
        readingKeys = append(readingKeys, instance.environment.keysAssembledFrom(currentKey)...)

        for _, readingKey := range readingKeys {
            if true == marks.markEnvironmentKey(readingKey) {
                markedKeys = append(markedKeys, readingKey)
            }
        }
    }
}

func (instance *Configuration) markParametersReadingLocked(marks secretMarks, name string, readsKey bool) []string {
    markedNames := make([]string, 0)

    for parameterName, parameter := range instance.parameters {
        if true == marks.isParameterMarked(parameterName) {
            continue
        }

        templateValue, isString := parameter.template.(string)
        if false == isString {
            continue
        }

        if true == templateReads(templateValue, name, readsKey) {
            marks.markParameter(parameterName)
            markedNames = append(markedNames, parameterName)
        }
    }

    return markedNames
}

/* %env(KEY)% reads a key's line or declared default, so those texts are templates too */
func (instance *Configuration) environmentKeysReadingLocked(name string, readsKey bool) []string {
    candidates := make(map[string]bool)
    if nil != instance.environment {
        for key := range instance.environment.values {
            candidates[key] = true
        }
    }

    for key := range instance.declaredEnvironmentKeys {
        candidates[key] = true
    }

    readingKeys := make([]string, 0)
    for key := range candidates {
        if true == readsKey && key == name {
            continue
        }

        text, isKnown := instance.environmentKeyText(key, true)
        if true == isKnown && true == templateReads(text, name, readsKey) {
            readingKeys = append(readingKeys, key)
        }
    }

    sort.Strings(readingKeys)

    return readingKeys
}

/* a doubled percent is a literal: "a%%%db.pass%" reads db.pass and "a%%db.pass%%" reads nothing */
func templateReferences(template string) ([]string, []string) {
    keys := make([]string, 0)
    names := make([]string, 0)

    index := 0
    for index < len(template) {
        if '%' != template[index] {
            index = index + 1

            continue
        }

        if index+1 < len(template) && '%' == template[index+1] {
            index = index + 2

            continue
        }

        fragment := template[index:]

        if true == strings.HasPrefix(fragment, "%env(") {
            innerEnd := len("%env(")
            for innerEnd < len(fragment) && '%' != fragment[innerEnd] {
                if ')' == fragment[innerEnd] && innerEnd+1 < len(fragment) && '%' == fragment[innerEnd+1] {
                    break
                }

                innerEnd = innerEnd + 1
            }

            if innerEnd < len(fragment) && '%' != fragment[innerEnd] {
                candidate := fragment[:innerEnd+2]

                submatches := envPlaceholderPattern.FindStringSubmatch(candidate)
                if nil != submatches && candidate == submatches[0] {
                    keys = append(keys, submatches[1])

                    index = index + len(candidate)

                    continue
                }
            }

            index = index + 1

            continue
        }

        parameterKey, consumedLength, _ := parseParameterPlaceholder(fragment)
        if 0 < consumedLength {
            names = append(names, parameterKey)
            index = index + consumedLength

            continue
        }

        index = index + 1
    }

    return keys, names
}

func templateReads(template string, name string, readsKey bool) bool {
    keys, names := templateReferences(template)
    if true == readsKey {
        return slices.Contains(keys, name)
    }

    return slices.Contains(names, name)
}

func (instance *Configuration) Names() []string {
    instance.mutex.RLock()

    names := make([]string, 0, len(instance.parameters))

    for name := range instance.parameters {
        names = append(names, name)
    }

    instance.mutex.RUnlock()

    sort.Strings(names)

    return names
}

func (instance *Configuration) applyDefaults(projectDirectory string) error {
    instance.registerDefaultParameters(projectDirectory)

    instance.logger.Debug(
        "configuration defaults applied",
        loggingcontract.Context{
            "projectDirectory": projectDirectory,
        },
    )

    return nil
}

/* EnvironmentKeyCount reports how many keys the .env artifacts contributed; zero almost always means the files were not found. */
func (instance *Configuration) EnvironmentKeyCount() int {
    return len(instance.environment.All())
}

func (instance *Configuration) applyEnvironmentOverrides() error {
    registerEnvironmentParametersErr := instance.registerEnvironmentParameters()
    if nil != registerEnvironmentParametersErr {
        return exception.NewError(
            "could not initialize the environment parameters",
            nil,
            registerEnvironmentParametersErr,
        )
    }

    instance.logger.Debug(
        "configuration environment overrides applied",
        loggingcontract.Context{
            "environmentKeys": len(instance.environment.All()),
        },
    )

    if 0 == len(instance.environment.All()) {
        instance.logger.Warning(
            "no environment keys were loaded from the .env artifacts; melody derives the project directory from the executable location (the working directory under go run), so a binary run from elsewhere does not find its .env files; a build with the environment files embedded reads them from the root of the embedded file system alone",
            loggingcontract.Context{
                "projectDirectory": instance.projectDirectoryParameterValue(),
            },
        )
    }

    return nil
}

/* the constructor's pass leaves the configuration unresolved, so registration order stays insignificant */
func (instance *Configuration) resolvePlaceholders() error {
    resolveErr := instance.resolveAll(true)
    if nil != resolveErr {
        return exception.NewError("could not resolve the config parameters", nil, resolveErr)
    }

    instance.resolved = false

    instance.logger.Debug("configuration parameters resolved", nil)

    return nil
}

func (instance *Configuration) buildCliConfiguration() error {
    cliConfigurationInstance, newCliConfigurationErr := newCliConfiguration(
        instance.MustGet(KernelCliName).MustString(),
        instance.MustGet(KernelCliDescription).MustString(),
    )
    if nil != newCliConfigurationErr {
        return exception.NewError("could not initialize the cli configuration", nil, newCliConfigurationErr)
    }

    instance.cli = cliConfigurationInstance

    instance.logger.Debug("configuration cli initialized", nil)

    return nil
}

func (instance *Configuration) buildKernelConfiguration() error {
    teardownTimeout, teardownTimeoutErr := checkedParameterLimit(instance.MustGet(KernelTeardownTimeout), TeardownTimeoutKey, TeardownTimeoutRule())
    if nil != teardownTimeoutErr {
        return teardownTimeoutErr
    }

    scopeTeardownTimeout, scopeTeardownTimeoutErr := checkedParameterLimit(instance.MustGet(KernelScopeTeardownTimeout), ScopeTeardownTimeoutKey, container.ScopeTeardownTimeoutRule())
    if nil != scopeTeardownTimeoutErr {
        return scopeTeardownTimeoutErr
    }

    containerCreationWaiters, containerCreationWaitersErr := checkedParameterLimit(instance.MustGet(KernelContainerCreationWaiters), ContainerCreationWaitersKey, container.CreationWaitersRule())
    if nil != containerCreationWaitersErr {
        return containerCreationWaitersErr
    }

    containerTeardownSequential, containerTeardownSequentialErr := checkedParameterSwitch(instance.MustGet(KernelContainerTeardownSequential), ContainerTeardownSequentialKey)
    if nil != containerTeardownSequentialErr {
        return containerTeardownSequentialErr
    }

    kernelConfigurationInstance, newKernelConfigurationErr := newKernelConfiguration(
        instance.MustGet(KernelDefaultMode).MustString(),
        instance.MustGet(KernelProcessRole).MustString(),
        instance.MustGet(KernelEnvironment).MustString(),
        instance.MustGet(KernelProjectDirectory).MustString(),
        instance.MustGet(KernelLogsDirectory).MustString(),
        instance.MustGet(KernelLogPath).MustString(),
        instance.MustGet(KernelLogLevel).MustString(),
        instance.MustGet(KernelCacheDirectory).MustString(),
        teardownTimeout,
        scopeTeardownTimeout,
        containerCreationWaiters,
    )
    if nil != newKernelConfigurationErr {
        return exception.NewError(
            "could not initialize the kernel configuration",
            nil,
            instance.secretRefusal(newKernelConfigurationErr, KernelDefaultMode, KernelProcessRole, KernelEnvironment, KernelProjectDirectory, KernelLogsDirectory, KernelLogPath, KernelLogLevel, KernelCacheDirectory),
        )
    }

    kernelConfigurationInstance.containerTeardownSequential = containerTeardownSequential

    namespace, namespaceErr := instance.resolveNamespace()
    if nil != namespaceErr {
        return namespaceErr
    }

    kernelConfigurationInstance.namespace = namespace

    supportedFormatVersions, supportedFormatVersionsErr := legacyv3.ResolveSupportedFormatVersions(instance.supportedFormatVersions)
    if nil != supportedFormatVersionsErr {
        return exception.NewError(
            "the supported format versions are refused",
            exceptioncontract.Context{"field": "ApplicationConfig.SupportedFormatVersions"},
            supportedFormatVersionsErr,
        )
    }

    kernelConfigurationInstance.supportedFormatVersions = supportedFormatVersions

    logFileMode, logFileModeErr := checkedParameterJournalMode(instance.MustGet(KernelLogFileMode), LogFileModeKey, internal.JournalFileModeFloor, internal.JournalFileModeRefusal)
    if nil != logFileModeErr {
        return logFileModeErr
    }

    logDirectoryMode, logDirectoryModeErr := checkedParameterJournalMode(instance.MustGet(KernelLogDirectoryMode), LogDirectoryModeKey, internal.JournalDirectoryModeFloor, internal.JournalDirectoryModeRefusal)
    if nil != logDirectoryModeErr {
        return logDirectoryModeErr
    }

    cacheDirectoryMode, cacheDirectoryModeErr := checkedParameterJournalMode(instance.MustGet(KernelCacheDirectoryMode), CacheDirectoryModeKey, internal.JournalDirectoryModeFloor, internal.DirectoryModeRefusal)
    if nil != cacheDirectoryModeErr {
        return cacheDirectoryModeErr
    }

    logRotateMaxBytes, logRotateMaxBytesErr := checkedParameterLimit(instance.MustGet(KernelLogRotateMaxBytes), LogRotateMaxBytesKey, logging.RotationMaxBytesRule())
    if nil != logRotateMaxBytesErr {
        return logRotateMaxBytesErr
    }

    logRotateMaxAge, logRotateMaxAgeErr := checkedParameterLimit(instance.MustGet(KernelLogRotateMaxAge), LogRotateMaxAgeKey, logging.RotationMaxAgeRule())
    if nil != logRotateMaxAgeErr {
        return logRotateMaxAgeErr
    }

    logRotateMaxGenerations, logRotateMaxGenerationsErr := checkedParameterLimit(instance.MustGet(KernelLogRotateMaxGenerations), LogRotateMaxGenerationsKey, logging.RotationMaxGenerationsRule())
    if nil != logRotateMaxGenerationsErr {
        return logRotateMaxGenerationsErr
    }

    logRotateCompress, logRotateCompressErr := checkedParameterSwitch(instance.MustGet(KernelLogRotateCompress), LogRotateCompressKey)
    if nil != logRotateCompressErr {
        return logRotateCompressErr
    }

    kernelConfigurationInstance.logRotateMaxBytes = logRotateMaxBytes
    kernelConfigurationInstance.logRotateMaxAge = logRotateMaxAge
    kernelConfigurationInstance.logRotateMaxGenerations = logRotateMaxGenerations
    kernelConfigurationInstance.logRotateCompress = logRotateCompress.Value
    kernelConfigurationInstance.logFileMode = logFileMode
    kernelConfigurationInstance.logDirectoryMode = logDirectoryMode
    kernelConfigurationInstance.cacheDirectoryMode = cacheDirectoryMode

    bootWarningsIgnored, bootWarningsIgnoredErr := checkedBootWarningsIgnored(splitConfigurationList(instance.MustGet(KernelBootWarningsIgnored).MustString()))
    if nil != bootWarningsIgnoredErr {
        return instance.secretRefusal(bootWarningsIgnoredErr, KernelBootWarningsIgnored)
    }

    kernelConfigurationInstance.bootWarningsIgnored = bootWarningsIgnored

    secret, secretGenerated, secretErr := resolveKernelSecret(instance.MustGet(KernelSecret).MustString(), kernelConfigurationInstance.environment, instance.weakSecretAdmitted)
    if nil != secretErr {
        return secretErr
    }

    kernelConfigurationInstance.secret = secret
    kernelConfigurationInstance.secretGenerated = secretGenerated

    instance.kernel = kernelConfigurationInstance

    instance.logger.Debug("configuration kernel initialized", nil)

    return nil
}

/* the field is judged even under a key, so a malformed one never waits for the key to go */
func (instance *Configuration) resolveNamespace() (string, error) {
    if "" != instance.namespace {
        if refusal := namespaceRefusal(instance.namespace, "field", "ApplicationConfig.Namespace"); nil != refusal {
            return "", refusal
        }
    }

    namespace := instance.MustGet(KernelNamespace).MustString()
    if "" == namespace {
        if "" == instance.namespace {
            return DefaultNamespace, nil
        }

        return instance.namespace, nil
    }

    if refusal := namespaceRefusal(namespace, "environmentKey", NamespaceKey); nil != refusal {
        return "", instance.secretRefusal(refusal, KernelNamespace)
    }

    return namespace, nil
}

func namespaceRefusal(namespace string, sourceName string, source string) error {
    validateErr := ValidateNamespace(namespace)
    if nil == validateErr {
        return nil
    }

    refusal := exception.FromError(validateErr)
    refusal.SetContextValue(sourceName, source)

    return refusal
}

func (instance *Configuration) buildHttpConfiguration() error {
    httpMaxRequestBodyBytes, httpMaxRequestBodyBytesErr := resolveParameter(instance.MustGet(KernelHttpMaxRequestBodyBytes), HttpMaxRequestBodyBytesKey, MaxRequestBodyBytesRule())
    if nil != httpMaxRequestBodyBytesErr {
        return httpMaxRequestBodyBytesErr
    }

    staticCacheMaxAge, staticCacheMaxAgeErr := resolveParameter(instance.MustGet(KernelStaticCacheMaxAge), StaticCacheMaxAgeKey, StaticCacheMaxAgeRule())
    if nil != staticCacheMaxAgeErr {
        return staticCacheMaxAgeErr
    }

    staticCacheDisabledSwitch, staticCacheDisabledErr := checkedParameterSwitch(instance.MustGet(KernelStaticCacheDisabled), StaticCacheDisabledKey)
    if nil != staticCacheDisabledErr {
        return staticCacheDisabledErr
    }

    /* an empty line is unset and reads false, the cache on */
    staticCacheDisabled := staticCacheDisabledSwitch.Value

    staticExcludedPaths := splitConfigurationList(instance.MustGet(KernelStaticExcludedPaths).MustString())

    sessionTtl, sessionTtlErr := resolveParameter(instance.MustGet(KernelHttpSessionTtl), HttpSessionTtlKey, SessionTtlRule())
    if nil != sessionTtlErr {
        return sessionTtlErr
    }

    sessionTombstoneRetention, sessionTombstoneRetentionErr := resolveParameter(instance.MustGet(KernelHttpSessionTombstoneRetention), HttpSessionTombstoneRetentionKey, SessionTombstoneRetentionRule())
    if nil != sessionTombstoneRetentionErr {
        return sessionTombstoneRetentionErr
    }

    sessionStorageTimeout, sessionStorageTimeoutErr := resolveParameter(instance.MustGet(KernelHttpSessionStorageTimeout), HttpSessionStorageTimeoutKey, SessionStorageTimeoutRule())
    if nil != sessionStorageTimeoutErr {
        return sessionStorageTimeoutErr
    }

    sessionMaxSessions, sessionMaxSessionsErr := resolveParameter(instance.MustGet(KernelHttpSessionMaxSessions), HttpSessionMaxSessionsKey, SessionMaxSessionsRule())
    if nil != sessionMaxSessionsErr {
        return sessionMaxSessionsErr
    }

    shutdownTimeout, shutdownTimeoutErr := checkedParameterLimit(instance.MustGet(KernelHttpShutdownTimeout), HttpShutdownTimeoutKey, ShutdownTimeoutRule())
    if nil != shutdownTimeoutErr {
        return shutdownTimeoutErr
    }

    serverLimits := httpServerLimits{}

    var serverLimitErr error
    if serverLimits.readTimeout, serverLimitErr = checkedParameterLimit(instance.MustGet(KernelHttpReadTimeout), HttpReadTimeoutKey, HttpReadTimeoutRule()); nil != serverLimitErr {
        return serverLimitErr
    }

    if serverLimits.readHeaderTimeout, serverLimitErr = checkedParameterLimit(instance.MustGet(KernelHttpReadHeaderTimeout), HttpReadHeaderTimeoutKey, HttpReadHeaderTimeoutRule()); nil != serverLimitErr {
        return serverLimitErr
    }

    if serverLimits.writeTimeout, serverLimitErr = checkedParameterLimit(instance.MustGet(KernelHttpWriteTimeout), HttpWriteTimeoutKey, HttpWriteTimeoutRule()); nil != serverLimitErr {
        return serverLimitErr
    }

    if serverLimits.idleTimeout, serverLimitErr = checkedParameterLimit(instance.MustGet(KernelHttpIdleTimeout), HttpIdleTimeoutKey, HttpIdleTimeoutRule()); nil != serverLimitErr {
        return serverLimitErr
    }

    if serverLimits.maxHeaderBytes, serverLimitErr = checkedParameterLimit(instance.MustGet(KernelHttpMaxHeaderBytes), HttpMaxHeaderBytesKey, HttpMaxHeaderBytesRule()); nil != serverLimitErr {
        return serverLimitErr
    }

    if serverLimits.unavailableRetryAfter, serverLimitErr = checkedUnavailableRetryAfter(instance.MustGet(KernelHttpUnavailableRetryAfter)); nil != serverLimitErr {
        return serverLimitErr
    }

    if serverLimits.sessionEmptyOnOutage, serverLimitErr = checkedSessionEmptyOnOutage(instance.MustGet(KernelHttpSessionEmptyOnOutage)); nil != serverLimitErr {
        return serverLimitErr
    }

    if serverLimits.sessionCookieSecure, serverLimitErr = checkedSessionCookieSecure(instance.MustGet(KernelHttpSessionCookieSecure)); nil != serverLimitErr {
        return serverLimitErr
    }

    if serverLimitErr = checkedSessionCookieDomain(instance.MustGet(KernelHttpSessionCookieDomain)); nil != serverLimitErr {
        return serverLimitErr
    }

    if serverLimitErr = checkedTrustedProxies(instance.MustGet(KernelHttpTrustedProxies)); nil != serverLimitErr {
        return serverLimitErr
    }

    slidingExpirySwitch, slidingExpiryErr := checkedParameterSwitch(instance.MustGet(KernelHttpSessionSlidingExpiry), HttpSessionSlidingExpiryKey)
    if nil != slidingExpiryErr {
        return slidingExpiryErr
    }

    serverLimits.sessionSlidingExpiry = slidingExpirySwitch.Value

    if serverLimits.sessionTouchInterval, serverLimitErr = checkedParameterLimit(instance.MustGet(KernelHttpSessionTouchInterval), HttpSessionTouchIntervalKey, SessionTouchIntervalRule()); nil != serverLimitErr {
        return serverLimitErr
    }

    if serverLimitErr = checkedSessionSliding(serverLimits.sessionSlidingExpiry, serverLimits.sessionTouchInterval, sessionTtl); nil != serverLimitErr {
        return serverLimitErr
    }

    if serverLimits.sessionMaxPerAccount, serverLimitErr = checkedParameterLimit(instance.MustGet(KernelHttpSessionMaxPerAccount), HttpSessionMaxPerAccountKey, SessionMaxPerAccountRule()); nil != serverLimitErr {
        return serverLimitErr
    }

    if serverLimits.sessionMaxTtl, serverLimitErr = checkedParameterLimit(instance.MustGet(KernelHttpSessionMaxTtl), HttpSessionMaxTtlKey, SessionMaxTtlRule()); nil != serverLimitErr {
        return serverLimitErr
    }

    if serverLimitErr = checkedSessionMaxTtl(serverLimits.sessionMaxTtl, sessionTtl); nil != serverLimitErr {
        return serverLimitErr
    }

    if serverLimits.sessionAbsoluteLifetime, serverLimitErr = checkedParameterLimit(instance.MustGet(KernelHttpSessionAbsoluteLifetime), HttpSessionAbsoluteLifetimeKey, SessionAbsoluteLifetimeRule()); nil != serverLimitErr {
        return serverLimitErr
    }

    if serverLimitErr = checkedSessionAbsoluteLifetime(serverLimits.sessionAbsoluteLifetime, serverLimits.sessionMaxTtl); nil != serverLimitErr {
        return serverLimitErr
    }

    normalizedFieldPublicUrl, fieldPublicUrlRefusal := internal.NormalizePublicUrl(instance.httpPublicUrl)
    if "" != fieldPublicUrlRefusal {
        return exception.NewError(
            "the public url is refused",
            exceptioncontract.Context{"field": "ApplicationConfig.HttpPublicUrl", "environmentKey": HttpPublicUrlKey, "value": internal.RedactUrlUserInfoForDiagnostics(instance.httpPublicUrl), "reason": fieldPublicUrlRefusal},
            nil,
        )
    }

    publicUrl := instance.MustGet(KernelHttpPublicUrl).MustString()
    if "" == publicUrl {
        publicUrl = normalizedFieldPublicUrl
    }

    httpConfigurationInstance, newHttpConfigurationErr := newHttpConfiguration(
        instance.MustGet(KernelHttpAddress).MustString(),
        publicUrl,
        instance.MustGet(KernelDefaultLocale).MustString(),
        instance.MustGet(KernelPublicDirectory).MustString(),
        instance.MustGet(KernelStaticIndexFile).MustString(),
        httpMaxRequestBodyBytes,
        staticCacheDisabled,
        staticCacheMaxAge,
        staticExcludedPaths,
        sessionTtl,
        sessionTombstoneRetention,
        sessionStorageTimeout,
        sessionMaxSessions,
        shutdownTimeout,
        serverLimits,
    )
    if nil != newHttpConfigurationErr {
        return exception.NewError(
            "could not initialize the http configuration",
            nil,
            instance.secretRefusal(newHttpConfigurationErr, KernelHttpAddress, KernelHttpPublicUrl, KernelDefaultLocale, KernelPublicDirectory, KernelStaticIndexFile, KernelStaticExcludedPaths),
        )
    }

    instance.http = httpConfigurationInstance

    instance.logger.Debug("configuration http initialized", nil)

    return nil
}

func (instance *Configuration) registerEnvironmentParameters() error {
    environment := instance.environment.All()

    /* sorted so the boot fails on the same reserved-prefix key every run */
    environmentKeys := make([]string, 0, len(environment))
    for environmentKey := range environment {
        environmentKeys = append(environmentKeys, environmentKey)
    }
    sort.Strings(environmentKeys)

    for _, environmentKey := range environmentKeys {
        if true == instance.isReserved(environmentKey) {
            return exception.NewError(
                "environment key uses reserved parameter prefix",
                exceptioncontract.Context{
                    "environmentKey": environmentKey,
                },
                nil,
            )
        }
    }

    return nil
}

func (instance *Configuration) isReserved(name string) bool {
    return strings.HasPrefix(name, "kernel.")
}

/* lock-free: it runs at construction and under the write lock */
func (instance *Configuration) getInternalParameter(name string) *Parameter {
    parameter, exists := instance.parameters[name]
    if false == exists || nil == parameter {
        return nil
    }

    return parameter
}

var _ configcontract.Configuration = (*Configuration)(nil)
