package contract

import (
    "github.com/precision-soft/melody/v4/internal"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
)

/* BootWarningContextKey is the context key every boot warning carries its code under, the framework's and a module's alike, so a journal filter selects them by one key */
const BootWarningContextKey = internal.BootWarningContextKey

/* the framework's own boot warning codes, the names MELODY_BOOT_WARNINGS_IGNORED lists and a journal filter selects */
const (
    BootWarningNameFirewallDoorReachUnknown                   = internal.BootWarningNameFirewallDoorReachUnknown
    BootWarningNameSessionUnboundedTtlOnBoundedDefaultStorage = internal.BootWarningNameSessionUnboundedTtlOnBoundedDefaultStorage
    BootWarningNameProcessEnvironmentVariableIgnored          = internal.BootWarningNameProcessEnvironmentVariableIgnored
    BootWarningNameStaticCacheMaxAgeIgnored                   = internal.BootWarningNameStaticCacheMaxAgeIgnored
    BootWarningNameRetryPolicyServiceIgnored                  = internal.BootWarningNameRetryPolicyServiceIgnored
    BootWarningNameServiceBuiltAtBootFailed                   = internal.BootWarningNameServiceBuiltAtBootFailed
    BootWarningNameCsrfDisabledOnLoginFirewall                = internal.BootWarningNameCsrfDisabledOnLoginFirewall
    BootWarningNameMessageBusConfigIgnored                    = internal.BootWarningNameMessageBusConfigIgnored
    BootWarningNameRoleHierarchyNotApplied                    = internal.BootWarningNameRoleHierarchyNotApplied
    BootWarningNameSessionInMemoryStorage                     = internal.BootWarningNameSessionInMemoryStorage
    BootWarningNameCacheInMemoryBackend                       = internal.BootWarningNameCacheInMemoryBackend
    BootWarningNameAttributeOutsideRolePrefix                 = internal.BootWarningNameAttributeOutsideRolePrefix
    BootWarningNameMailerLogTransportOutsideDevelopment       = internal.BootWarningNameMailerLogTransportOutsideDevelopment
    BootWarningNameTotpInMemoryReplayGuard                    = internal.BootWarningNameTotpInMemoryReplayGuard
    BootWarningNameHmacInMemoryNonceGuard                     = internal.BootWarningNameHmacInMemoryNonceGuard
    BootWarningNameStaticCompressedCacheUnavailable           = internal.BootWarningNameStaticCompressedCacheUnavailable
    BootWarningNameKernelSecretGenerated                      = internal.BootWarningNameKernelSecretGenerated
    BootWarningNameTeardownCollaboratorFiledAfterBoot         = internal.BootWarningNameTeardownCollaboratorFiledAfterBoot
)

/* BootWarning is a hazard a module's configuration admits, written once beside the framework's boot warnings. */
type BootWarning struct {
    Name    string
    Message string
    Context loggingcontract.Context
}

/* BootWarningConfig is how a declared boot warning code is written; it holds no field yet, and every zero value is the default. */
type BootWarningConfig struct{}

/* BootWarningRegistrar is handed to a module before the configuration resolves. */
type BootWarningRegistrar interface {
    DeclareBootWarning(name string, config BootWarningConfig)

    AddBootWarning(warning BootWarning)
}

/* BootWarningModule declares the boot warning codes a module writes and adds its warnings. */
type BootWarningModule interface {
    Module
    RegisterBootWarnings(registrar BootWarningRegistrar)
}

/* HttpRouteBootWarningRegistrar is handed to a module once the routes and the security configuration are compiled. */
type HttpRouteBootWarningRegistrar interface {
    AddBootWarning(warning BootWarning)

    PathCoverage(path string) securitycontract.PathCoverage
}

/* HttpRouteBootWarningModule adds the boot warnings that depend on the compiled security configuration or the routes. */
type HttpRouteBootWarningModule interface {
    BootWarningModule
    RegisterHttpRouteBootWarnings(registrar HttpRouteBootWarningRegistrar)
}
