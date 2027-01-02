package config

import (
    "errors"
    "strings"
    "testing"

    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/internal"
)

func TestConfiguration_RefusesATemplateReadingAnUnsetKernelParameterThatHoldsItsKeyAsWritten(t *testing.T) {
    for parameterName := range internal.KeyAsWrittenKernelParameters {
        configuration := mustConfigurationFromValues(t, map[string]string{})
        configuration.RegisterRuntime("app.reader", "%"+parameterName+"%:cache")

        resolveErr := configuration.Resolve()
        var refusal *exception.Error
        for current := resolveErr; nil != current; current = errors.Unwrap(current) {
            if candidate, isRefusal := current.(*exception.Error); true == isRefusal && true == strings.Contains(candidate.Message(), "holds its key as written") {
                refusal = candidate
            }
        }

        if nil == refusal || parameterName != refusal.Context()["parameterKey"] || "app.reader" != refusal.Context()["parameterName"] || "" == refusal.Context()["readThrough"] {
            t.Fatalf("%s: expected the template refused naming the reader, the parameter and the door to its value, got %v", parameterName, resolveErr)
        }
    }
}

func TestConfiguration_AdmitsATemplateReadingAKernelParameterWhoseKeyIsSet(t *testing.T) {
    configuration := mustConfigurationFromValues(t, map[string]string{NamespaceKey: "myapp"})
    configuration.RegisterRuntime("app.cache_prefix", "%"+KernelNamespace+"%:cache")
    mustResolve(t, configuration)

    if "myapp:cache" != configuration.MustGet("app.cache_prefix").MustString() {
        t.Fatalf("expected the namespace the key set, got %q", configuration.MustGet("app.cache_prefix").MustString())
    }
}

func TestKeyAsWrittenKernelParameters_AreTheKernelParametersOfTheirConstants(t *testing.T) {
    constants := []string{
        KernelNamespace, KernelHttpPublicUrl, KernelHttpShutdownTimeout, KernelTeardownTimeout, KernelScopeTeardownTimeout,
        KernelContainerCreationWaiters, KernelContainerTeardownSequential, KernelHttpReadTimeout, KernelHttpReadHeaderTimeout,
        KernelHttpWriteTimeout, KernelHttpIdleTimeout, KernelHttpMaxHeaderBytes, KernelHttpUnavailableRetryAfter,
        KernelHttpSessionEmptyOnOutage, KernelHttpSessionCookieSecure, KernelHttpSessionCookieDomain, KernelHttpTrustedProxies, KernelHttpSessionTouchInterval,
        KernelHttpSessionMaxTtl, KernelSecret,
    }

    if len(constants) != len(internal.KeyAsWrittenKernelParameters) {
        t.Fatalf("expected %d parameters, got %d", len(constants), len(internal.KeyAsWrittenKernelParameters))
    }

    for _, constant := range constants {
        if _, listed := internal.KeyAsWrittenKernelParameters[constant]; false == listed {
            t.Fatalf("expected %s listed", constant)
        }
    }
}
