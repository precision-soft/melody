package contract

import (
    "github.com/precision-soft/melody/v4/internal"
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
    BootWarningNameOpenApiUnreadableStringOption              = internal.BootWarningNameOpenApiUnreadableStringOption
    BootWarningNameEnvironmentFilesIgnored                    = internal.BootWarningNameEnvironmentFilesIgnored
    BootWarningNameHttpContextNeverCancelled                 = internal.BootWarningNameHttpContextNeverCancelled
)

/* BootWarning is a hazard a configuration admits, written once beside the framework's boot warnings: the one type a module adds, the security builder answers and the framework writes. */
type BootWarning = internal.BootWarning

/* BootWarningConfig is how a declared boot warning code is written; it holds no field yet, and every zero value is the default. */
type BootWarningConfig struct{}

/* BootWarningAdder adds a warning under a code its module declared; both boot warning registrars carry it. */
type BootWarningAdder interface {
    AddBootWarning(warning BootWarning)
}

/* BootWarningRegistrar is handed to a module before the configuration resolves. */
type BootWarningRegistrar interface {
    BootWarningAdder

    DeclareBootWarning(name string, config BootWarningConfig)
}

/* BootWarningModule declares the boot warning codes a module writes and adds its warnings. */
type BootWarningModule interface {
    Module
    RegisterBootWarnings(registrar BootWarningRegistrar)
}

/* HttpRouteBootWarningRegistrar is handed to a module once the routes and the security configuration are compiled; it declares no code, since MELODY_BOOT_WARNINGS_IGNORED was judged against the codes declared before. */
type HttpRouteBootWarningRegistrar interface {
    BootWarningAdder

    PathCoverage(path string) securitycontract.PathCoverage
}

/* HttpRouteBootWarningModule adds the boot warnings that depend on the compiled security configuration or the routes. */
type HttpRouteBootWarningModule interface {
    BootWarningModule
    RegisterHttpRouteBootWarnings(registrar HttpRouteBootWarningRegistrar)
}
