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

/* the log transport writes every message, a reset link or a one-time code included, to the journal in clear: a staging deployment may mean it, so it is a warning, not a refusal. Read where the warnings are written, after the services built at boot. */
func (instance *Application) collectLogTransportOutsideDevelopment() {
    if 0 == internal.LogTransportsBuilt() || config.EnvironmentDevelopment == instance.configuration.Kernel().Environment() {
        return
    }

    instance.bootWarnings = append(instance.bootWarnings, instance.logTransportOutsideDevelopmentWarning())
}

func (instance *Application) logTransportOutsideDevelopmentWarning() internal.BootWarning {
    return internal.BootWarning{
        Name:    internal.BootWarningNameMailerLogTransportOutsideDevelopment,
        Message: "a mailer log transport was built outside the development environment: every message it is handed, its recipients, subject and bodies, is written to the journal instead of being delivered; wire a delivering transport, or silence the code where the journal is meant to hold the mail",
        Context: loggingcontract.Context{"environment": instance.configuration.Kernel().Environment(), "transports": internal.LogTransportsBuilt()},
    }
}

/* armLogTransportWarningAfterBoot writes the warning once for the first log transport a provider builds after the warnings were written, when the boot built none */
func (instance *Application) armLogTransportWarningAfterBoot(logger loggingcontract.Logger, ignored []string) {
    if 0 < internal.LogTransportsBuilt() || config.EnvironmentDevelopment == instance.configuration.Kernel().Environment() || true == slices.Contains(ignored, internal.BootWarningNameMailerLogTransportOutsideDevelopment) {
        return
    }

    var writeOnce sync.Once

    instance.disarmLogTransportWarning = internal.ArmLogTransportBuiltAfterBoot(func() {
        writeOnce.Do(func() {
            internal.WriteBootWarning(logger, instance.logTransportOutsideDevelopmentWarning())
        })
    })
}

/* a single replica may mean the in-process guard, so it is a warning, not a refusal */
func (instance *Application) collectTotpInMemoryReplayGuardOutsideDevelopment() {
    if 0 == internal.InMemoryTotpReplayGuardsBuilt() || config.EnvironmentDevelopment == instance.configuration.Kernel().Environment() {
        return
    }

    instance.bootWarnings = append(instance.bootWarnings, internal.BootWarning{
        Name:    internal.BootWarningNameTotpInMemoryReplayGuard,
        Message: "a totp second factor authenticator was built on its default in-process replay guard: a code accepted by one replica can be replayed on another within its validity window; set TotpSecondFactorAuthenticatorConfig.ReplayGuard to a shared guard, or silence the code where one replica serves",
        Context: loggingcontract.Context{"environment": instance.configuration.Kernel().Environment(), "authenticators": internal.InMemoryTotpReplayGuardsBuilt()},
    })
}

/* a single replica may mean the in-process guard, so it is a warning, not a refusal */
func (instance *Application) collectHmacInMemoryNonceGuardOutsideDevelopment() {
    if 0 == internal.InMemoryHmacNonceGuardsBuilt() || config.EnvironmentDevelopment == instance.configuration.Kernel().Environment() {
        return
    }

    instance.bootWarnings = append(instance.bootWarnings, internal.BootWarning{
        Name:    internal.BootWarningNameHmacInMemoryNonceGuard,
        Message: "an hmac token source was built on its default in-process nonce guard: an envelope accepted by one replica can be replayed once on every other within its validity window; set HmacTokenSourceConfig.NonceGuard to a shared guard, or silence the code where one replica serves",
        Context: loggingcontract.Context{"environment": instance.configuration.Kernel().Environment(), "sources": internal.InMemoryHmacNonceGuardsBuilt()},
    })
}
