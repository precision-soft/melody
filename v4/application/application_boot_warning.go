package application

import (
    "slices"
    "sync"

    applicationcontract "github.com/precision-soft/melody/v4/application/contract"
    "github.com/precision-soft/melody/v4/config"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/internal"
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
        Context: loggingcontract.Context{"environment": instance.configuration.Kernel().Environment(), "transports": internal.LogTransportsBuilt()},
    }
}

/* builtValueWarning is a boot warning about a kind of value a provider may build at boot or after it: the boot writes it when one was built, and the first one built after the warnings were written writes it then */
type builtValueWarning struct {
    name    string
    built   func() int64
    arm     func(hook func()) func()
    warning func() internal.BootWarning
    /* httpOnly marks a value that serves http alone, a firewall's, so a console run does not warn of it */
    httpOnly bool
}

func (instance *Application) builtValueWarnings() []builtValueWarning {
    return []builtValueWarning{
        {name: internal.BootWarningNameMailerLogTransportOutsideDevelopment, built: internal.LogTransportsBuilt, arm: internal.ArmLogTransportBuiltAfterBoot, warning: instance.logTransportOutsideDevelopmentWarning},
        {name: internal.BootWarningNameTotpInMemoryReplayGuard, built: internal.InMemoryTotpReplayGuardsBuilt, arm: internal.ArmInMemoryTotpReplayGuardBuiltAfterBoot, warning: instance.totpInMemoryReplayGuardWarning, httpOnly: true},
        {name: internal.BootWarningNameHmacInMemoryNonceGuard, built: internal.InMemoryHmacNonceGuardsBuilt, arm: internal.ArmInMemoryHmacNonceGuardBuiltAfterBoot, warning: instance.hmacInMemoryNonceGuardWarning, httpOnly: true},
    }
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
        if 0 == warning.built() || false == instance.builtValueWarningApplies(warning) {
            continue
        }

        instance.bootWarnings = append(instance.bootWarnings, warning.warning())
    }
}

/* armBuiltValueWarningsAfterBoot writes each warning once for the first value of its kind a provider builds after the warnings were written, when the boot built none */
func (instance *Application) armBuiltValueWarningsAfterBoot(logger loggingcontract.Logger, ignored []string) {
    for _, warning := range instance.builtValueWarnings() {
        if 0 < warning.built() || false == instance.builtValueWarningApplies(warning) || true == slices.Contains(ignored, warning.name) {
            continue
        }

        var writeOnce sync.Once
        warningOf := warning.warning

        instance.disarmBuiltValueWarnings = append(instance.disarmBuiltValueWarnings, warning.arm(func() {
            writeOnce.Do(func() {
                internal.WriteBootWarning(logger, warningOf())
            })
        }))
    }
}

/* a single replica may mean the in-process guard, so it is a warning, not a refusal */
func (instance *Application) totpInMemoryReplayGuardWarning() internal.BootWarning {
    return internal.BootWarning{
        Name:    internal.BootWarningNameTotpInMemoryReplayGuard,
        Message: "a totp second factor authenticator was built on its default in-process replay guard: a code accepted by one replica can be replayed on another within its validity window; set TotpSecondFactorAuthenticatorConfig.ReplayGuard to a shared guard, or silence the code where one replica serves",
        Context: loggingcontract.Context{"environment": instance.configuration.Kernel().Environment(), "authenticators": internal.InMemoryTotpReplayGuardsBuilt()},
    }
}

/* a single replica may mean the in-process guard, so it is a warning, not a refusal */
func (instance *Application) hmacInMemoryNonceGuardWarning() internal.BootWarning {
    return internal.BootWarning{
        Name:    internal.BootWarningNameHmacInMemoryNonceGuard,
        Message: "an hmac token source was built on its default in-process nonce guard: an envelope accepted by one replica can be replayed once on every other within its validity window; set HmacTokenSourceConfig.NonceGuard to a shared guard, or silence the code where one replica serves",
        Context: loggingcontract.Context{"environment": instance.configuration.Kernel().Environment(), "sources": internal.InMemoryHmacNonceGuardsBuilt()},
    }
}

/* a pair handed over before the boot warnings' logger is known waits for it */
type lateTeardownCollaborators struct {
    mutex   sync.Mutex
    logger  loggingcontract.Logger
    ignored bool
    armed   bool
    queued  [][2]string
}

func (instance *lateTeardownCollaborators) record(holderServiceName string, collaboratorServiceName string) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    if false == instance.armed {
        instance.queued = append(instance.queued, [2]string{holderServiceName, collaboratorServiceName})

        return
    }

    instance.writeLocked(holderServiceName, collaboratorServiceName)
}

func (instance *lateTeardownCollaborators) arm(logger loggingcontract.Logger, ignored bool) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.logger = logger
    instance.ignored = ignored
    instance.armed = true

    for _, pair := range instance.queued {
        instance.writeLocked(pair[0], pair[1])
    }

    instance.queued = nil
}

func (instance *lateTeardownCollaborators) writeLocked(holderServiceName string, collaboratorServiceName string) {
    if true == instance.ignored {
        return
    }

    internal.WriteBootWarning(instance.logger, teardownCollaboratorFiledAfterBootWarning(holderServiceName, collaboratorServiceName))
}

func teardownCollaboratorFiledAfterBootWarning(holderServiceName string, collaboratorServiceName string) internal.BootWarning {
    return internal.BootWarning{
        Name:    internal.BootWarningNameTeardownCollaboratorFiledAfterBoot,
        Message: "a service built during the boot holds a service filed only after it: the teardown cannot order the pair, so the holder may close after what it holds; declare the collaborator in the holder's RegisterOptions.TeardownDependencyNames",
        Context: loggingcontract.Context{"serviceName": holderServiceName, "collaborator": collaboratorServiceName},
    }
}
