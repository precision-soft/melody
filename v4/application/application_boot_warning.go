package application

import (
    "slices"
    "sync"

    applicationcontract "github.com/precision-soft/melody/v4/application/contract"
    "github.com/precision-soft/melody/v4/config"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/internal/openapiseam"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
)

/* populated lazily, since tests assemble a bare Application without the constructor */
func (instance *Application) bootWarningRegistryOf() *internal.BootWarningRegistry {
    if nil == instance.bootWarningRegistry {
        instance.bootWarningRegistry = internal.NewBootWarningRegistry()
        instance.bootWarningOwners = make(map[string]string)
    }

    return instance.bootWarningRegistry
}

func (instance *Application) bootModuleBootWarnings() {
    registry := instance.bootWarningRegistryOf()

    for _, moduleInstance := range instance.modules {
        if bootWarningModule, isBootWarningModule := moduleInstance.(applicationcontract.BootWarningModule); true == isBootWarningModule {
            bootWarningModule.RegisterBootWarnings(&moduleBootWarningRegistrar{
                application: instance,
                registry:    registry,
                moduleName:  moduleInstance.Name(),
            })
        }
    }

    instance.bootWarningRegistrarsSealed = true
}

type moduleBootWarningRegistrar struct {
    application *Application
    registry    *internal.BootWarningRegistry
    moduleName  string
}

/* refuseSealed refuses a registrar a module kept past RegisterBootWarnings: a code declared later escapes the judgement of MELODY_BOOT_WARNINGS_IGNORED, and a warning added later is never written */
func (instance *moduleBootWarningRegistrar) refuseSealed(door string) {
    if true == instance.application.bootWarningRegistrarsSealed {
        exception.Panic(exception.NewError(
            "a module used its boot warning registrar after RegisterBootWarnings returned",
            exceptioncontract.Context{"module": instance.moduleName, "door": door},
            nil,
        ))
    }
}

func (instance *moduleBootWarningRegistrar) DeclareBootWarning(name string, warningConfig applicationcontract.BootWarningConfig) {
    instance.refuseSealed("DeclareBootWarning")

    if "" == name {
        exception.Panic(exception.NewError(
            "a module declared a boot warning with an empty name",
            exceptioncontract.Context{"module": instance.moduleName},
            nil,
        ))
    }

    owner, declaredByModule := instance.application.bootWarningOwners[name]

    /* a module declaring one of its codes twice */
    if true == declaredByModule && owner == instance.moduleName {
        return
    }

    if false == instance.registry.Declare(name) {
        if false == declaredByModule {
            owner = "the framework"
        }

        exception.Panic(exception.NewError(
            "a module declared a boot warning name another owner already holds",
            exceptioncontract.Context{"module": instance.moduleName, "name": name, "owner": owner},
            nil,
        ))
    }

    instance.application.bootWarningOwners[name] = instance.moduleName
}

func (instance *moduleBootWarningRegistrar) AddBootWarning(warning applicationcontract.BootWarning) {
    instance.refuseSealed("AddBootWarning")

    instance.application.addModuleBootWarning(instance.moduleName, warning)
}

func (instance *Application) addModuleBootWarning(moduleName string, warning applicationcontract.BootWarning) {
    if owner, declaredByModule := instance.bootWarningOwners[warning.Name]; false == declaredByModule || owner != moduleName {
        exception.Panic(exception.NewError(
            "a module added a boot warning under a name it did not declare",
            exceptioncontract.Context{"module": moduleName, "name": warning.Name},
            nil,
        ))
    }

    if "" == warning.Message {
        exception.Panic(exception.NewError(
            "a module added a boot warning with an empty message",
            exceptioncontract.Context{"module": moduleName, "name": warning.Name},
            nil,
        ))
    }

    instance.bootWarnings = append(instance.bootWarnings, internal.BootWarning{
        Name:    warning.Name,
        Message: warning.Message,
        Context: warning.Context,
    })
}

func (instance *Application) bootModuleHttpRouteBootWarnings() {
    instance.bootWarningRegistryOf()

    for _, moduleInstance := range instance.modules {
        /* the hook alone is asserted, so a module that declares no code is refused rather than skipped */
        routeBootWarningModule, hasRouteBootWarnings := moduleInstance.(interface {
            RegisterHttpRouteBootWarnings(registrar applicationcontract.HttpRouteBootWarningRegistrar)
        })
        if false == hasRouteBootWarnings {
            continue
        }

        if _, isBootWarningModule := moduleInstance.(applicationcontract.BootWarningModule); false == isBootWarningModule {
            exception.Panic(exception.NewError(
                "a module adds http route boot warnings and declares no boot warning code: it implements RegisterHttpRouteBootWarnings without RegisterBootWarnings",
                exceptioncontract.Context{"module": moduleInstance.Name()},
                nil,
            ))
        }

        routeBootWarningModule.RegisterHttpRouteBootWarnings(&httpRouteBootWarningRegistrar{
            application: instance,
            moduleName:  moduleInstance.Name(),
        })
    }

    instance.httpRouteBootWarningRegistrarsSealed = true
}

type httpRouteBootWarningRegistrar struct {
    application *Application
    moduleName  string
}

/* a registrar kept past RegisterHttpRouteBootWarnings adds a warning no process writes */
func (instance *httpRouteBootWarningRegistrar) refuseSealed(door string) {
    if true == instance.application.httpRouteBootWarningRegistrarsSealed {
        exception.Panic(exception.NewError(
            "a module used its http route boot warning registrar after RegisterHttpRouteBootWarnings returned",
            exceptioncontract.Context{"module": instance.moduleName, "door": door},
            nil,
        ))
    }
}

func (instance *httpRouteBootWarningRegistrar) AddBootWarning(warning applicationcontract.BootWarning) {
    instance.refuseSealed("AddBootWarning")

    instance.application.addModuleBootWarning(instance.moduleName, warning)
}

func (instance *httpRouteBootWarningRegistrar) PathCoverage(path string) securitycontract.PathCoverage {
    instance.refuseSealed("PathCoverage")

    return instance.application.securityConfiguration.PathCoverage(path)
}

/* the codes are judged at boot, after the modules declared theirs; the syntax of the list was judged when the configuration was built */
func (instance *Application) refuseUnknownBootWarningCodes() {
    registry := instance.bootWarningRegistryOf()

    for index, code := range instance.configuration.Kernel().BootWarningsIgnored() {
        if false == registry.Known(code) {
            exception.Panic(exception.NewError(
                "boot warning code names no boot warning the framework or a module writes",
                exceptioncontract.Context{
                    "environmentKey": config.BootWarningsIgnoredKey,
                    "index":          index,
                    "code":           code,
                    "codes":          registry.Names(),
                },
                nil,
            ))
        }
    }
}

var _ applicationcontract.BootWarningRegistrar = (*moduleBootWarningRegistrar)(nil)
var _ applicationcontract.HttpRouteBootWarningRegistrar = (*httpRouteBootWarningRegistrar)(nil)

/* a staging deployment may mean the log transport, so it is a warning, not a refusal */
func (instance *Application) logTransportOutsideDevelopmentWarning() internal.BootWarning {
    return internal.BootWarning{
        Name:    internal.BootWarningNameMailerLogTransportOutsideDevelopment,
        Message: "a mailer log transport was built outside the development environment: every message it is handed, its recipients, subject and bodies, is written to the journal instead of being delivered; wire a delivering transport, or silence the code where the journal is meant to hold the mail",
        Context: loggingcontract.Context{"environment": instance.configuration.Kernel().Environment(), "transports": instance.builtValueCount(internal.BootWarningNameMailerLogTransportOutsideDevelopment)},
    }
}

/* builtValueWarning is written by the boot when this application built a value of its kind, otherwise by the first one built after */
type builtValueWarning struct {
    name    string
    claim   func(owns func() bool) *internal.BuiltValueClaim
    warning func() internal.BootWarning
    /* httpOnly marks a value that serves http alone, a firewall's, so a console run does not warn of it */
    httpOnly bool
}

func (instance *Application) builtValueWarnings() []builtValueWarning {
    return []builtValueWarning{
        {name: internal.BootWarningNameMailerLogTransportOutsideDevelopment, claim: internal.ClaimLogTransportsBuilt, warning: instance.logTransportOutsideDevelopmentWarning},
        {name: internal.BootWarningNameTotpInMemoryReplayGuard, claim: internal.ClaimInMemoryTotpReplayGuardsBuilt, warning: instance.totpInMemoryReplayGuardWarning, httpOnly: true},
        {name: internal.BootWarningNameHmacInMemoryNonceGuard, claim: internal.ClaimInMemoryHmacNonceGuardsBuilt, warning: instance.hmacInMemoryNonceGuardWarning, httpOnly: true},
    }
}

/* claimBuiltValues takes this application's share of every kind, before any provider of the boot runs */
func (instance *Application) claimBuiltValues() {
    if nil != instance.builtValueClaims {
        return
    }

    owns := func() bool { return false }
    if owner, probes := instance.kernel.ServiceContainer().(interface{ OwnsCreationOnCurrentGoroutine() bool }); true == probes {
        owns = owner.OwnsCreationOnCurrentGoroutine
    }

    instance.builtValueClaims = make(map[string]*internal.BuiltValueClaim)
    for _, warning := range instance.builtValueWarnings() {
        instance.builtValueClaims[warning.name] = warning.claim(owns)
    }
}

func (instance *Application) releaseBuiltValueClaims() {
    for _, claim := range instance.builtValueClaims {
        claim.Release()
    }
}

/* builtValueCount answers this application's share, the process count where the application claimed none */
func (instance *Application) builtValueCount(name string) int64 {
    if claim, claimed := instance.builtValueClaims[name]; true == claimed {
        return claim.Built()
    }

    switch name {
    case internal.BootWarningNameMailerLogTransportOutsideDevelopment:
        return internal.LogTransportsBuilt()
    case internal.BootWarningNameTotpInMemoryReplayGuard:
        return internal.InMemoryTotpReplayGuardsBuilt()
    case internal.BootWarningNameHmacInMemoryNonceGuard:
        return internal.InMemoryHmacNonceGuardsBuilt()
    }

    return 0
}

/* the http process alone serves a firewall; a run without runtime flags is judged as one, the default mode */
func (instance *Application) builtValueWarningApplies(warning builtValueWarning) bool {
    if config.EnvironmentDevelopment == instance.configuration.Kernel().Environment() {
        return false
    }

    if false == warning.httpOnly || nil == instance.runtimeFlags {
        return true
    }

    return config.ModeCli != instance.runtimeFlags.Mode()
}

/* collectBuiltValueWarnings files the warning of every kind of value the boot built */
func (instance *Application) collectBuiltValueWarnings() {
    for _, warning := range instance.builtValueWarnings() {
        if 0 == instance.builtValueCount(warning.name) || false == instance.builtValueWarningApplies(warning) {
            continue
        }

        instance.bootWarnings = append(instance.bootWarnings, warning.warning())
    }
}

/* armBuiltValueWarningsAfterBoot writes each warning once for the first value of its kind this application builds after the warnings were written, when the boot built none */
func (instance *Application) armBuiltValueWarningsAfterBoot(logger loggingcontract.Logger, ignored []string) {
    for _, warning := range instance.builtValueWarnings() {
        claim, claimed := instance.builtValueClaims[warning.name]
        if false == claimed || 0 < claim.Built() || false == instance.builtValueWarningApplies(warning) || true == slices.Contains(ignored, warning.name) {
            continue
        }

        var writeOnce sync.Once
        warningOf := warning.warning

        claim.ArmAfterBoot(func() {
            writeOnce.Do(func() {
                internal.WriteBootWarning(logger, warningOf())
            })
        })
    }
}

/* a single replica may mean the in-process guard, so it is a warning, not a refusal */
func (instance *Application) totpInMemoryReplayGuardWarning() internal.BootWarning {
    return internal.BootWarning{
        Name:    internal.BootWarningNameTotpInMemoryReplayGuard,
        Message: "a totp second factor authenticator was built on its default in-process replay guard: a code accepted by one replica can be replayed on another within its validity window; set TotpSecondFactorAuthenticatorConfig.ReplayGuard to a shared guard, or silence the code where one replica serves",
        Context: loggingcontract.Context{"environment": instance.configuration.Kernel().Environment(), "authenticators": instance.builtValueCount(internal.BootWarningNameTotpInMemoryReplayGuard)},
    }
}

/* a single replica may mean the in-process guard, so it is a warning, not a refusal */
func (instance *Application) hmacInMemoryNonceGuardWarning() internal.BootWarning {
    return internal.BootWarning{
        Name:    internal.BootWarningNameHmacInMemoryNonceGuard,
        Message: "an hmac token source was built on its default in-process nonce guard: an envelope accepted by one replica can be replayed once on every other within its validity window; set HmacTokenSourceConfig.NonceGuard to a shared guard, or silence the code where one replica serves",
        Context: loggingcontract.Context{"environment": instance.configuration.Kernel().Environment(), "sources": instance.builtValueCount(internal.BootWarningNameHmacInMemoryNonceGuard)},
    }
}

/* a late collaborator handed over before the boot warnings' logger is known waits for it */
type lateTeardownCollaborators struct {
    mutex   sync.Mutex
    logger  loggingcontract.Logger
    ignored bool
    armed   bool
    queued  [][3]string
}

func (instance *lateTeardownCollaborators) record(closingServiceName string, holderServiceName string, collaboratorServiceName string) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    if false == instance.armed {
        instance.queued = append(instance.queued, [3]string{closingServiceName, holderServiceName, collaboratorServiceName})

        return
    }

    instance.writeLocked(closingServiceName, holderServiceName, collaboratorServiceName)
}

func (instance *lateTeardownCollaborators) arm(logger loggingcontract.Logger, ignored bool) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.logger = logger
    instance.ignored = ignored
    instance.armed = true

    for _, late := range instance.queued {
        instance.writeLocked(late[0], late[1], late[2])
    }

    instance.queued = nil
}

func (instance *lateTeardownCollaborators) writeLocked(closingServiceName string, holderServiceName string, collaboratorServiceName string) {
    if true == instance.ignored {
        return
    }

    internal.WriteBootWarning(instance.logger, teardownCollaboratorFiledAfterBootWarning(closingServiceName, holderServiceName, collaboratorServiceName))
}

/* the closing service is the holder itself, or a service the teardown closes that reaches the holder in the graph */
func teardownCollaboratorFiledAfterBootWarning(closingServiceName string, holderServiceName string, collaboratorServiceName string) internal.BootWarning {
    return internal.BootWarning{
        Name:    internal.BootWarningNameTeardownCollaboratorFiledAfterBoot,
        Message: "a service built during the boot holds a service filed only after it, and a service the teardown closes is that holder or reaches it: the teardown cannot order the closing service after the collaborator, so it may close after what it uses; declare the collaborator in the closing service's RegisterOptions.TeardownDependencyNames",
        Context: loggingcontract.Context{"serviceName": closingServiceName, "holder": holderServiceName, "collaborator": collaboratorServiceName},
    }
}

/* the application may only write the type, or only read it, so it is a warning, not a refusal */
func unreadableStringOptionWarning(option openapiseam.UnreadableStringOption) internal.BootWarning {
    return internal.BootWarning{
        Name:    internal.BootWarningNameOpenApiUnreadableStringOption,
        Message: "a field under the json string option cannot read what it writes: its type declares UnmarshalText and no codec that writes, so encoding/json writes the scalar in a string, \"5\", and refuses it back, asking for a json string inside the string; declare MarshalText beside UnmarshalText and drop the string option, or silence the code where the field travels one way",
        Context: loggingcontract.Context{"route": option.Route, "type": option.TypeName, "field": option.FieldName},
    }
}
