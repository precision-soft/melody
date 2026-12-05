package config

import (
    "os"
    "time"

    "github.com/precision-soft/melody/v4/.example/cli"
    "github.com/precision-soft/melody/v4/.example/service"
    "github.com/precision-soft/melody/v4/.example/twofactor"
    melodyapplicationcontract "github.com/precision-soft/melody/v4/application/contract"
    melodybound "github.com/precision-soft/melody/v4/bound"
    melodyclicontract "github.com/precision-soft/melody/v4/cli/contract"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodykernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
    melodylock "github.com/precision-soft/melody/v4/lock"
    melodysecurity "github.com/precision-soft/melody/v4/security"
    melodywiring "github.com/precision-soft/melody/v4/wiring"
)

/* RegisterCliCommands contributes the application's own commands; the framework and the outbox and amqp modules register theirs. */
func (instance *Module) RegisterCliCommands(kernelInstance melodykernelcontract.Kernel) []melodyclicontract.Command {
    commands := []melodyclicontract.Command{
        cli.NewApplicationInformationCommand(),
        cli.NewCatalogReportRefreshCommand(),
        cli.NewCurrencyRefreshRatesCommand(),
        cli.NewProductListCommand(),
        cli.NewMessageBusDispatchCommand(
            instance.messageBusDispatch,
            instance.messageBusConsume,
            instance.messageBusTransport,
            kernelInstance.Clock(),
        ),
        cli.NewAuthenticationTokenCommand(instance.jwtKeys, instance.jwtCurrentKeyId),
        cli.NewInternalSignCommand(
            melodycontainer.Lazy[*melodysecurity.HmacEnvelopeSigner](kernelInstance.ServiceContainer(), ServiceInternalAuthSigner),
            instance.internalAuthSigner,
        ),
        cli.NewTotpCodeCommand(os.Stdin),
        cli.NewMailSendCommand(instance.mailer),
        cli.NewDatabaseResetCommand(),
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
        ),
        melodywiring.NewGenerateCommand(NewWiringBindSet(), NewWiringGenerateConfig()),
    }

    /* the ttl is crash-safety only: the lock is refreshed while the command runs */
    commands = append(
        commands,
        melodylock.NewExclusiveCommand(
            cli.NewExclusiveTickCommand(),
            melodylock.NewLazyLocker(kernelInstance.ServiceContainer()),
            melodylock.ExclusiveCommandConfig{
                Ttl: melodybound.Of(30 * time.Second),
            },
        ),
    )

    return commands
}

var _ melodyapplicationcontract.CliModule = (*Module)(nil)
