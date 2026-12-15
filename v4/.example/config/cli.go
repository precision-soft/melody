package config

import (
    "os"
    "time"

    "github.com/precision-soft/melody/v4/.example/cli"
    "github.com/precision-soft/melody/v4/.example/persistence"
    "github.com/precision-soft/melody/v4/.example/service"
    "github.com/precision-soft/melody/v4/.example/twofactor"
    melodyapplicationcontract "github.com/precision-soft/melody/v4/application/contract"
    melodybound "github.com/precision-soft/melody/v4/bound"
    melodyclicontract "github.com/precision-soft/melody/v4/cli/contract"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodykernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
    melodylock "github.com/precision-soft/melody/v4/lock"
    melodysecurity "github.com/precision-soft/melody/v4/security"
    melodywiring "github.com/precision-soft/melody/v4/wiring"
)

/* RegisterCliCommands contributes the application's own commands; the framework and the outbox and amqp modules register theirs. */
func (instance *Module) RegisterCliCommands(kernelInstance melodykernelcontract.Kernel, registrar melodyapplicationcontract.CliCommandRegistrar) {
    for _, command := range instance.cliCommands(kernelInstance) {
        registrar.AddCliCommand(melodyapplicationcontract.CliCommandRegistration{Command: command})
    }
}

func (instance *Module) cliCommands(kernelInstance melodykernelcontract.Kernel) []melodyclicontract.Command {
    commands := []melodyclicontract.Command{
        cli.NewApplicationInformationCommand(),
        cli.NewCatalogReportRefreshCommand(),
        cli.NewProductListCommand(),
        cli.NewWelcomeResendCommand(
            instance.messageBusDispatch,
            instance.messageBusConsume,
            instance.messageBusTransport,
            kernelInstance.Clock(),
            welcomeAccountLookup(melodycontainer.Lazy[*service.UserService](kernelInstance.ServiceContainer(), service.ServiceUserService)),
        ),
        cli.NewAuthenticationTokenCommand(instance.jwtKeys, instance.jwtCurrentKeyId, instance.deviceIdentifierMaximumBytes()),
        cli.NewInternalSignCommand(
            melodycontainer.Lazy[*melodysecurity.HmacEnvelopeSigner](kernelInstance.ServiceContainer(), ServiceInternalAuthSigner),
            instance.internalAuthSigner,
        ),
        cli.NewTotpCodeCommand(os.Stdin),
        cli.NewDatabaseResetCommand(instance.configuration.Kernel().Environment()),
        cli.NewCacheClearCommand(),
        cli.NewAmqpCheckCommand(instance.amqpProvider(), instance.parameterValue(parameterAmqpDsn), []string{messageBusQueue, outboxNoticeQueue}),
        /* a container.Lazy handle, so the boot-phase composition never races the container */
        cli.NewGrantRoleCommand(
            melodycontainer.Lazy[*service.UserService](kernelInstance.ServiceContainer(), service.ServiceUserService),
        ),
        cli.NewUserCreateCommand(
            melodycontainer.Lazy[*service.UserService](kernelInstance.ServiceContainer(), service.ServiceUserService),
            os.Stdin,
        ),
        /* an account that lost its authenticator and every recovery code is reset by an operator here */
        cli.NewTwoFactorResetCommand(
            melodycontainer.Lazy[*service.UserService](kernelInstance.ServiceContainer(), service.ServiceUserService),
            twofactor.StoreFromRuntime,
            recordTwoFactorRemoval,
        ),
        melodywiring.NewGenerateCommand(NewWiringBindSet(), NewWiringGenerateConfig()),
    }

    /* a scheduler launches the rate refresh on every instance and one of them reads the provider; the ttl is crash-safety only: the lock is refreshed while the command runs */
    commands = append(
        commands,
        melodylock.NewExclusiveCommand(
            cli.NewCurrencyRefreshRatesCommand(),
            melodylock.NewLazyLocker(kernelInstance.ServiceContainer()),
            melodylock.ExclusiveCommandConfig{
                Ttl: melodybound.Of(30 * time.Second),
            },
        ),
    )

    return commands
}

func recordTwoFactorRemoval(transactionRuntime melodycontainercontract.Runtime, actor string, userId string) error {
    storage, resolveErr := melodyruntime.FromRuntime[*persistence.CatalogStorage](transactionRuntime, persistence.ServiceCatalogStorage)
    if nil != resolveErr {
        return resolveErr
    }

    return storage.RecordTwoFactorRemoval(transactionRuntime, actor, userId)
}

func welcomeAccountLookup(userService *melodycontainer.LazyService[*service.UserService]) cli.WelcomeAccountLookup {
    return func(runtimeInstance melodycontainercontract.Runtime, userId string) (bool, error) {
        resolved, resolveErr := userService.Resolve(runtimeInstance)
        if nil != resolveErr {
            return false, resolveErr
        }

        _, known, findErr := resolved.FindById(runtimeInstance, userId)

        return known, findErr
    }
}

var _ melodyapplicationcontract.CliModule = (*Module)(nil)
