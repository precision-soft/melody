package outbox

import (
    "reflect"

    applicationcontract "github.com/precision-soft/melody/v4/application/contract"
    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    kernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
)

/* ModuleConfig: a nil Relay registers no relay and no relay command, a nil Store no store and no maintenance command; the relay never closes its transport. */
type ModuleConfig struct {
    Store func(resolver containercontract.Resolver) (*Store, error)

    /* StoreBuiltAtBoot builds the store inside Boot, its failure following StoreBootFailure. */
    StoreBuiltAtBoot bool

    /* StoreBootFailure is BootFailureWarns when left out, a cli process building the store at first use; BootFailureFailsBoot builds it in every process. */
    StoreBootFailure containercontract.BootFailureMode

    Relay func(resolver containercontract.Resolver) (*Relay, error)

    RelayCommand RelayCommandConfig

    RequeueDeadCommand RequeueDeadCommandConfig

    PruneSentCommand PruneSentCommandConfig
}

func NewModule(config ModuleConfig) *Module {
    return &Module{config: config}
}

const ModuleName = "outbox"

type Module struct {
    config ModuleConfig
}

func (instance *Module) Name() string {
    return ModuleName
}

func (instance *Module) Description() string {
    return "registers the outbox store and relay services plus the relay, requeue-dead and prune-sent commands"
}

func (instance *Module) RegisterServices(registrar applicationcontract.ServiceRegistrar) {
    if nil == instance.config.Relay && false == reflect.ValueOf(instance.config.RelayCommand).IsZero() {
        exception.Panic(exception.NewError(
            "the outbox module is handed a relay command configuration and has no relay",
            map[string]any{"field": "ModuleConfig.RelayCommand", "requires": "ModuleConfig.Relay"},
            nil,
        ))
    }

    /* Disabled is left out: switching off a command the module would not add anyway changes nothing */
    if nil == instance.config.Store {
        pruneSentCommand := instance.config.PruneSentCommand
        pruneSentCommand.Disabled = false

        for _, command := range []struct {
            field  string
            config any
        }{
            {field: "ModuleConfig.PruneSentCommand", config: pruneSentCommand},
        } {
            if false == reflect.ValueOf(command.config).IsZero() {
                exception.Panic(exception.NewError(
                    "the outbox module is handed a store command configuration and has no store",
                    map[string]any{"field": command.field, "requires": "ModuleConfig.Store"},
                    nil,
                ))
            }
        }
    }

    refuseABootModeWithoutAStoreBuiltAtBoot(instance.config)

    if nil != instance.config.Store {
        registrar.RegisterService(ServiceStore, instance.config.Store, containercontract.RegisterOptions{
            BuiltAtBoot: instance.config.StoreBuiltAtBoot,
            BootFailure: instance.config.StoreBootFailure,
        })
    }

    if nil != instance.config.Relay {
        registrar.RegisterService(ServiceRelay, instance.config.Relay, containercontract.RegisterOptions{})
    }
}

/* a boot mode the module cannot apply would be ignored silently */
func refuseABootModeWithoutAStoreBuiltAtBoot(config ModuleConfig) {
    hasStore := nil != config.Store

    if true == config.StoreBuiltAtBoot && false == hasStore {
        exception.Panic(exception.NewError(
            "the outbox module is handed a boot mode and has no store built at boot",
            map[string]any{"field": "ModuleConfig.StoreBuiltAtBoot", "requires": "ModuleConfig.Store"},
            nil,
        ))
    }

    if containercontract.BootFailureWarns != config.StoreBootFailure && (false == hasStore || false == config.StoreBuiltAtBoot) {
        requires := "ModuleConfig.StoreBuiltAtBoot"
        if false == hasStore {
            requires = "ModuleConfig.Store"
        }

        exception.Panic(exception.NewError(
            "the outbox module is handed a boot mode and has no store built at boot",
            map[string]any{"field": "ModuleConfig.StoreBootFailure", "requires": requires},
            nil,
        ))
    }
}

func (instance *Module) RegisterCliCommands(kernelInstance kernelcontract.Kernel, registrar applicationcontract.CliCommandRegistrar) {
    for _, command := range instance.cliCommands(kernelInstance) {
        registrar.AddCliCommand(applicationcontract.CliCommandRegistration{Command: command})
    }
}

func (instance *Module) cliCommands(kernelInstance kernelcontract.Kernel) []clicontract.Command {
    var commands []clicontract.Command

    if nil != instance.config.Relay {
        commands = append(commands, NewRelayCommand(instance.config.RelayCommand))
    }

    if nil != instance.config.Store && false == instance.config.RequeueDeadCommand.Disabled {
        commands = append(commands, NewRequeueDeadCommand(instance.config.RequeueDeadCommand))
    }

    if nil != instance.config.Store && false == instance.config.PruneSentCommand.Disabled {
        commands = append(commands, NewPruneSentCommand(instance.config.PruneSentCommand))
    }

    return commands
}

var (
    _ applicationcontract.Module        = (*Module)(nil)
    _ applicationcontract.ServiceModule = (*Module)(nil)
    _ applicationcontract.CliModule     = (*Module)(nil)
)
