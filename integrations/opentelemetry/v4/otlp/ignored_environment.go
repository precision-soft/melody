package otlp

import (
    "os"
    "strings"

    applicationcontract "github.com/precision-soft/melody/v4/application/contract"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

/* IgnoredEnvironmentBootWarningName is the code of the warning naming the OTEL_EXPORTER_OTLP_*, sampler, batch delay and service keys of the environment that Config overrides. */
const IgnoredEnvironmentBootWarningName = "opentelemetry.otlp.ignoredEnvironment"

const ignoredEnvironmentWarningMessage = "otlp exporter environment keys are ignored: the endpoint is the module's Endpoint, the transport Config.Protocol and Config.Insecure, the headers Config.Headers, the sampler Config.Sampling, the batch delay Config.BatchTimeout and the service name and version Config.ServiceName and Config.ServiceVersion"

/* ignoredEnvironmentKeys are the OTEL_EXPORTER_OTLP_*, sampler and batch delay keys the provider overrides from Config */
var ignoredEnvironmentKeys = []string{
    "OTEL_EXPORTER_OTLP_ENDPOINT",
    "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT",
    "OTEL_EXPORTER_OTLP_INSECURE",
    "OTEL_EXPORTER_OTLP_TRACES_INSECURE",
    "OTEL_EXPORTER_OTLP_HEADERS",
    "OTEL_EXPORTER_OTLP_TRACES_HEADERS",
    "OTEL_EXPORTER_OTLP_PROTOCOL",
    "OTEL_EXPORTER_OTLP_TRACES_PROTOCOL",
    "OTEL_TRACES_SAMPLER",
    "OTEL_TRACES_SAMPLER_ARG",
    "OTEL_BSP_SCHEDULE_DELAY",
}

/* ignoredEnvironmentWarningOf names the ignored keys the process environment sets, never their values, which may carry a token; false when it sets none */
func ignoredEnvironmentWarningOf() (applicationcontract.BootWarning, bool) {
    present := make([]string, 0)
    for _, key := range ignoredEnvironmentKeys {
        if _, set := os.LookupEnv(key); true == set {
            present = append(present, key)
        }
    }

    if _, set := os.LookupEnv("OTEL_SERVICE_NAME"); true == set {
        present = append(present, "OTEL_SERVICE_NAME")
    }

    if resourceAttributes, set := os.LookupEnv("OTEL_RESOURCE_ATTRIBUTES"); true == set && true == resourceAttributesNameTheService(resourceAttributes) {
        present = append(present, "OTEL_RESOURCE_ATTRIBUTES")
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

/* resourceAttributesNameTheService answers whether an OTEL_RESOURCE_ATTRIBUTES list sets service.name or service.version, the two attributes the provider writes from Config over the environment's; its other attributes are kept */
func resourceAttributesNameTheService(resourceAttributes string) bool {
    for _, pair := range strings.Split(resourceAttributes, ",") {
        key, _, _ := strings.Cut(pair, "=")
        if trimmed := strings.TrimSpace(key); "service.name" == trimmed || "service.version" == trimmed {
            return true
        }
    }

    return false
}
