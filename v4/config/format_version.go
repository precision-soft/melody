package config

import (
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/internal"
    serializercontract "github.com/precision-soft/melody/v4/serializer/contract"
)

/* SupportedFormatVersionsFromRuntime answers the format versions of the runtime's configuration, and the current version alone on any resolution failure, so a reader that cannot learn the application's versions admits no earlier one than the application may have declared. */
func SupportedFormatVersionsFromRuntime(runtimeInstance containercontract.Runtime) []serializercontract.FormatVersion {
    configuration, configurationErr := ConfigFromRuntime(runtimeInstance)
    if nil != configurationErr || true == internal.IsNilInterface(configuration) {
        return []serializercontract.FormatVersion{serializercontract.FormatVersionCurrent}
    }

    kernelConfiguration := configuration.Kernel()
    if true == internal.IsNilInterface(kernelConfiguration) {
        return []serializercontract.FormatVersion{serializercontract.FormatVersionCurrent}
    }

    return kernelConfiguration.SupportedFormatVersions()
}
