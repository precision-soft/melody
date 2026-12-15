package cron

import (
    melodyconfig "github.com/precision-soft/melody/v4/config"
    configcontract "github.com/precision-soft/melody/v4/config/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

const (
    ParameterUser             = "melody.cron.user"
    ParameterLogsDirectory    = "melody.cron.logs_directory"
    ParameterBinary           = "melody.cron.binary"
    ParameterDestinationFile  = "melody.cron.destination_file"
    ParameterHeartbeatPath    = "melody.cron.heartbeat.path"
    ParameterHeartbeatEnabled = "melody.cron.heartbeat.enabled"
    ParameterTemplate         = "melody.cron.template"
    ParameterImage            = "melody.cron.k8s.image"
    ParameterNamespace        = "melody.cron.k8s.namespace"
    ParameterRestartPolicy    = "melody.cron.k8s.restart_policy"
)

const (
    UserKey             = "MELODY_CRON_USER"
    LogsDirectoryKey    = "MELODY_CRON_LOGS_DIRECTORY"
    BinaryKey           = "MELODY_CRON_BINARY"
    DestinationFileKey  = "MELODY_CRON_DESTINATION_FILE"
    HeartbeatPathKey    = "MELODY_CRON_HEARTBEAT_PATH"
    HeartbeatEnabledKey = "MELODY_CRON_HEARTBEAT_ENABLED"
    TemplateKey         = "MELODY_CRON_TEMPLATE"
    ImageKey            = "MELODY_CRON_K8S_IMAGE"
    NamespaceKey        = "MELODY_CRON_K8S_NAMESPACE"
    RestartPolicyKey    = "MELODY_CRON_K8S_RESTART_POLICY"
)

const (
    retiredParameterLogsDirectory = "melody.cron.logs_dir"
    retiredParameterHeartbeatPath = "melody.cron.heartbeat_path"
)

/* the names the third major read, each refused at boot naming its successor, so a renamed parameter is never ignored in silence */
var retiredParameterSuccessors = []struct {
    retired   string
    successor string
}{
    {retired: retiredParameterLogsDirectory, successor: ParameterLogsDirectory},
    {retired: retiredParameterHeartbeatPath, successor: ParameterHeartbeatPath},
}

const (
    defaultDestinationFile = "%kernel.project_directory%/generated_conf/cron/crontab"
    defaultLogsDirectory   = "%kernel.logs_directory%/cron"
)

/* KeyDefaults are the values the ten keys take when no .env file sets them; a zero field takes the module's own default. */
type KeyDefaults struct {
    User             string
    LogsDirectory    string
    Binary           string
    DestinationFile  string
    HeartbeatPath    string
    HeartbeatEnabled configcontract.Switch
    Template         string
    Image            string
    Namespace        string
    RestartPolicy    string
}

/* environmentKeys answers the ten keys the module owns, for Module.RegisterEnvironmentKeys. */
func environmentKeys(defaults KeyDefaults) []configcontract.EnvironmentKey {
    heartbeatEnabled := ""
    if true == defaults.HeartbeatEnabled.IsSet {
        heartbeatEnabled = "false"
        if true == defaults.HeartbeatEnabled.Value {
            heartbeatEnabled = "true"
        }
    }

    return []configcontract.EnvironmentKey{
        {Key: UserKey, Parameter: ParameterUser, Field: "cron.KeyDefaults.User", Default: defaults.User},
        {Key: LogsDirectoryKey, Parameter: ParameterLogsDirectory, Field: "cron.KeyDefaults.LogsDirectory", Default: textOrDefault(defaults.LogsDirectory, defaultLogsDirectory)},
        {Key: BinaryKey, Parameter: ParameterBinary, Field: "cron.KeyDefaults.Binary", Default: defaults.Binary},
        {Key: DestinationFileKey, Parameter: ParameterDestinationFile, Field: "cron.KeyDefaults.DestinationFile", Default: textOrDefault(defaults.DestinationFile, defaultDestinationFile)},
        {Key: HeartbeatPathKey, Parameter: ParameterHeartbeatPath, Field: "cron.KeyDefaults.HeartbeatPath", Default: defaults.HeartbeatPath},
        {Key: HeartbeatEnabledKey, Parameter: ParameterHeartbeatEnabled, Field: "cron.KeyDefaults.HeartbeatEnabled", Default: heartbeatEnabled, Rule: melodyconfig.SwitchKeyRule()},
        {Key: TemplateKey, Parameter: ParameterTemplate, Field: "cron.KeyDefaults.Template", Default: textOrDefault(defaults.Template, TemplateNameCrontab)},
        {Key: ImageKey, Parameter: ParameterImage, Field: "cron.KeyDefaults.Image", Default: defaults.Image},
        {Key: NamespaceKey, Parameter: ParameterNamespace, Field: "cron.KeyDefaults.Namespace", Default: defaults.Namespace, Rule: namespaceKeyRule{}},
        {Key: RestartPolicyKey, Parameter: ParameterRestartPolicy, Field: "cron.KeyDefaults.RestartPolicy", Default: defaults.RestartPolicy, Rule: melodyconfig.ChoiceKeyRule([]string{"OnFailure", "Never"})},
    }
}

func refuseRetiredParameters(configuration configcontract.Configuration) {
    if nil == configuration {
        return
    }

    for _, retiredParameter := range retiredParameterSuccessors {
        if nil == configuration.Get(retiredParameter.retired) {
            continue
        }

        exception.Panic(exception.NewError(
            "the parameter "+retiredParameter.retired+" is retired: rename it to "+retiredParameter.successor,
            exceptioncontract.Context{"retiredParameter": retiredParameter.retired, "successor": retiredParameter.successor},
            nil,
        ))
    }
}

func textOrDefault(text string, defaultText string) string {
    if "" == text {
        return defaultText
    }

    return text
}

/* namespaceKeyRule admits an empty value as unset and otherwise the RFC 1123 label the generator requires */
type namespaceKeyRule struct{}

func (instance namespaceKeyRule) Check(text string, field string) error {
    if "" == text || true == isRfc1123Label(text) {
        return nil
    }

    return exception.NewError(
        "the k8s namespace is not a valid RFC 1123 label (lowercase alphanumerics and '-', starting and ending alphanumeric, at most 63 characters)",
        exceptioncontract.Context{"field": field},
        ErrK8sInvalidNamespace,
    )
}

func (instance namespaceKeyRule) Describe() string {
    return "rfc 1123 label"
}
