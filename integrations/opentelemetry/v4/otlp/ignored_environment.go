package otlp

import (
    "os"

    applicationcontract "github.com/precision-soft/melody/v4/application/contract"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

/* IgnoredEnvironmentBootWarningName is the code of the warning written when the process environment sets an OTEL_EXPORTER_OTLP_* endpoint, insecure or headers key, which the exporter would read and the provider overrides from Config, the code a process lists in MELODY_BOOT_WARNINGS_IGNORED to leave it out */
const IgnoredEnvironmentBootWarningName = "opentelemetry.otlp.ignoredEnvironment"

const ignoredEnvironmentWarningMessage = "otlp exporter environment keys are ignored: the endpoint is the module's Endpoint, the transport Config.Insecure and the headers Config.Headers"

/* ignoredEnvironmentKeys are the OTEL_EXPORTER_OTLP_* keys the provider overrides from Config */
var ignoredEnvironmentKeys = []string{
    "OTEL_EXPORTER_OTLP_ENDPOINT",
    "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT",
    "OTEL_EXPORTER_OTLP_INSECURE",
    "OTEL_EXPORTER_OTLP_TRACES_INSECURE",
    "OTEL_EXPORTER_OTLP_HEADERS",
    "OTEL_EXPORTER_OTLP_TRACES_HEADERS",
}

/* ignoredEnvironmentWarningOf names the ignored keys the process environment sets, never their values, which may carry a token; false when it sets none */
func ignoredEnvironmentWarningOf() (applicationcontract.BootWarning, bool) {
    present := make([]string, 0)
    for _, key := range ignoredEnvironmentKeys {
        if _, set := os.LookupEnv(key); true == set {
            present = append(present, key)
        }
    }

    if 0 == len(present) {
        return applicationcontract.BootWarning{}, false
    }

    return applicationcontract.BootWarning{
        Name:    IgnoredEnvironmentBootWarningName,
        Message: ignoredEnvironmentWarningMessage,
        Context: loggingcontract.Context{"keys": present},
    }, true
}
