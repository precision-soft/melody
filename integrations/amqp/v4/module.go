package amqp

import (
    "maps"
    "slices"

    applicationcontract "github.com/precision-soft/melody/v4/application/contract"
    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    kernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
)

/* ModuleConfig's services are built at first resolution and closed by the container, every transport before ServiceConnection. */
type ModuleConfig struct {
    /* Connection provides ServiceConnection; nil registers none. */
    Connection func(resolver containercontract.Resolver) (*Connection, error)

    /* ConnectionBuiltAtBoot builds the connection inside Boot, so an unreachable broker is known before the first request. */
    ConnectionBuiltAtBoot bool

    /* ConnectionBootFailure is BootFailureWarns when left out, a cli process dialing at first use; BootFailureFailsBoot dials in every process. */
    ConnectionBootFailure containercontract.BootFailureMode

    Transports map[string]func(resolver containercontract.Resolver) (*Transport, error)

    DeadLetterReplayCommand DeadLetterReplayCommandConfig
}

func NewModule(config ModuleConfig) *Module {
    return &Module{config: config}
}

/* ModuleName is the name the module registers under, the one a boot report and a module lookup carry */
const ModuleName = "amqp"

type Module struct {
    config ModuleConfig
}

func (instance *Module) Name() string {
    return ModuleName
}

func (instance *Module) Description() string {
    return "registers the amqp connection and transport services plus the dead-letter replay command"
}

func (instance *Module) RegisterServices(registrar applicationcontract.ServiceRegistrar) {
    for _, serviceName := range slices.Sorted(maps.Keys(instance.config.Transports)) {
        if nil == instance.config.Transports[serviceName] {
            exception.Panic(exception.NewError(
                "the amqp module is handed a nil transport provider",
                map[string]any{"field": "ModuleConfig.Transports", "transport": serviceName},
                nil,
            ))
        }
    }

    refuseABootModeWithoutAConnectionBuiltAtBoot(instance.config)

    if nil != instance.config.Connection {
        registerConnectionService(
            registrar,
            instance.config.Connection,
            containercontract.RegisterOptions{
                BuiltAtBoot: instance.config.ConnectionBuiltAtBoot,
                BootFailure: instance.config.ConnectionBootFailure,
            },
        )
    }

    for _, serviceName := range slices.Sorted(maps.Keys(instance.config.Transports)) {
        registerTransportService(registrar, serviceName, instance.config.Transports[serviceName])
    }
}

/* a boot mode the module cannot apply would be ignored silently */
func refuseABootModeWithoutAConnectionBuiltAtBoot(config ModuleConfig) {
    hasConnection := nil != config.Connection

    if true == config.ConnectionBuiltAtBoot && false == hasConnection {
        exception.Panic(exception.NewError(
            "the amqp module is handed a boot mode and has no connection built at boot",
            map[string]any{"field": "ModuleConfig.ConnectionBuiltAtBoot", "requires": "ModuleConfig.Connection"},
            nil,
        ))
    }

    if containercontract.BootFailureWarns != config.ConnectionBootFailure && (false == hasConnection || false == config.ConnectionBuiltAtBoot) {
        requires := "ModuleConfig.ConnectionBuiltAtBoot"
        if false == hasConnection {
            requires = "ModuleConfig.Connection"
        }

        exception.Panic(exception.NewError(
            "the amqp module is handed a boot mode and has no connection built at boot",
            map[string]any{"field": "ModuleConfig.ConnectionBootFailure", "requires": requires},
            nil,
        ))
    }
}

/* declared whatever the dsn, so MELODY_BOOT_WARNINGS_IGNORED may name it in every environment */
func (instance *Module) RegisterBootWarnings(registrar applicationcontract.BootWarningRegistrar) {
    registrar.DeclareBootWarning(BootWarningNamePlaintextDsn, applicationcontract.BootWarningConfig{})
}

func (instance *Module) RegisterCliCommands(kernelInstance kernelcontract.Kernel, registrar applicationcontract.CliCommandRegistrar) {
    for _, command := range instance.cliCommands(kernelInstance) {
        registrar.AddCliCommand(applicationcontract.CliCommandRegistration{Command: command})
    }
}

func (instance *Module) cliCommands(kernelInstance kernelcontract.Kernel) []clicontract.Command {
    if true == instance.config.DeadLetterReplayCommand.Disabled {
        return nil
    }

    return []clicontract.Command{
        NewDeadLetterReplayCommand(instance.config.DeadLetterReplayCommand),
    }
}

var (
    _ applicationcontract.Module            = (*Module)(nil)
    _ applicationcontract.CliModule         = (*Module)(nil)
    _ applicationcontract.ServiceModule     = (*Module)(nil)
    _ applicationcontract.BootWarningModule = (*Module)(nil)
)
