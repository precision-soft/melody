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
)

/* BootWarning is a hazard a module's configuration admits, written once into the configured journal beside the framework's own boot warnings. Name is the stable dotted code the module declared; Context names the configuration and never a value that may be a secret. */
type BootWarning struct {
    Name    string
    Message string
    Context loggingcontract.Context
}

/* BootWarningConfig is how a declared boot warning code is written; it holds no field yet, and every zero value is the default. */
type BootWarningConfig struct{}

/* BootWarningRegistrar is handed to a module before the configuration resolves. A declared code is one MELODY_BOOT_WARNINGS_IGNORED may list, in the http and the cli process alike; a warning added under it is written with the framework's boot warnings and honours that key. */
type BootWarningRegistrar interface {
    DeclareBootWarning(name string, config BootWarningConfig)

    AddBootWarning(warning BootWarning)
}

/* BootWarningModule declares the boot warning codes a module writes and adds the warnings its configuration calls for. A name held by the framework or by another module, a warning under a name the module did not declare, and an empty message fail the boot. */
type BootWarningModule interface {
    Module
    RegisterBootWarnings(registrar BootWarningRegistrar)
}

/* HttpRouteBootWarningRegistrar is handed to a module once the security configuration is compiled and every module registered its routes. A warning is added only under a code the module declared in RegisterBootWarnings, so MELODY_BOOT_WARNINGS_IGNORED judges it the same way; PathCoverage answers what the compiled security configuration states about a path. */
type HttpRouteBootWarningRegistrar interface {
    AddBootWarning(warning BootWarning)

    PathCoverage(path string) securitycontract.PathCoverage
}

/* HttpRouteBootWarningModule adds the boot warnings that depend on the compiled security configuration or on the registered routes, which RegisterBootWarnings runs too early to see; it runs after RegisterHttpRoutes, in the http and the cli process alike. */
type HttpRouteBootWarningModule interface {
    BootWarningModule
    RegisterHttpRouteBootWarnings(registrar HttpRouteBootWarningRegistrar)
}
