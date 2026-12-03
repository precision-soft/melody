package config

import (
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/internal/legacyv3"
    serializercontract "github.com/precision-soft/melody/v4/serializer/contract"
)

/* SupportedFormatVersionsFromRuntime answers the format versions of the runtime's configuration, the current version and the third major's on any resolution failure, as NamespaceFromRuntime answers its default, so a reader of a payload the framework wrote always has the versions to judge it by. */
func SupportedFormatVersionsFromRuntime(runtimeInstance containercontract.Runtime) []serializercontract.FormatVersion {
    configuration, configurationErr := ConfigFromRuntime(runtimeInstance)
    if nil != configurationErr || true == internal.IsNilInterface(configuration) {
        return legacyv3.DefaultSupportedFormatVersions()
    }

    kernelConfiguration := configuration.Kernel()
    if true == internal.IsNilInterface(kernelConfiguration) {
        return legacyv3.DefaultSupportedFormatVersions()
    }

    return kernelConfiguration.SupportedFormatVersions()
}
