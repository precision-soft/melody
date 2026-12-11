package config

import (
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

/* DefaultNamespace is the application namespace when neither MELODY_NAMESPACE nor ApplicationConfig.Namespace names one, so every store name keeps its spelling of the third major. */
const DefaultNamespace = "melody"

const namespaceMaximumLength = 32

/* NamespaceFromRuntime answers the runtime's application namespace, DefaultNamespace on any failure. */
func NamespaceFromRuntime(runtimeInstance containercontract.Runtime) string {
    configuration, configurationErr := ConfigFromRuntime(runtimeInstance)
    if nil != configurationErr || true == exception.IsNil(configuration) {
        return DefaultNamespace
    }

    kernelConfiguration := configuration.Kernel()
    if true == exception.IsNil(kernelConfiguration) || "" == kernelConfiguration.Namespace() {
        return DefaultNamespace
    }

    return kernelConfiguration.Namespace()
}

/* ValidateNamespace is the one rule of an application namespace; see .documentation/package/CONFIG.md. */
func ValidateNamespace(namespace string) error {
    if true == isWellFormedNamespace(namespace) {
        return nil
    }

    return exception.NewError(
        "the application namespace must be 1 to 32 characters of a-z, 0-9, _ and -, beginning and ending with a letter or a digit",
        exceptioncontract.Context{"value": namespace},
        nil,
    )
}

func isWellFormedNamespace(namespace string) bool {
    if 0 == len(namespace) || namespaceMaximumLength < len(namespace) {
        return false
    }

    for index := 0; index < len(namespace); index++ {
        character := namespace[index]
        isLetterOrDigit := ('a' <= character && 'z' >= character) || ('0' <= character && '9' >= character)

        if true == isLetterOrDigit {
            continue
        }

        if ('_' != character && '-' != character) || 0 == index || len(namespace)-1 == index {
            return false
        }
    }

    return true
}
