package pgsql

import (
    applicationcontract "github.com/precision-soft/melody/v4/application/contract"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/uptrace/bun"
)

/* ModuleConfig wires the pgsql module and its optional locker; see the README. */
type ModuleConfig struct {
    Database *bun.DB

    DatabaseFactory func(runtimeInstance containercontract.Runtime) (*bun.DB, error)

    /* Locker registers the session locker built from it under the framework's locker service name; nil registers none. */
    Locker *LockerConfig
}

func NewModule(config ModuleConfig) *Module {
    return &Module{config: config}
}

/* ModuleName is the name the module registers under, the one a boot report and a module lookup carry */
const ModuleName = "bunorm.pgsql"

type Module struct {
    config ModuleConfig
}

func (instance *Module) Name() string {
    return ModuleName
}

func (instance *Module) Description() string {
    return "registers the locker service backed by postgresql session advisory locks"
}

/* RegisterServices publishes the locker when its configuration is handed; handed one with no database, it fails the boot rather than publish nothing. */
func (instance *Module) RegisterServices(registrar applicationcontract.ServiceRegistrar) {
    if nil == instance.config.Locker {
        return
    }

    if nil != instance.config.Database && nil != instance.config.DatabaseFactory {
        exception.Panic(exception.NewError(
            "the pgsql module is handed both a database and a database factory",
            map[string]any{"field": "ModuleConfig.DatabaseFactory", "fields": []string{"ModuleConfig.Database", "ModuleConfig.DatabaseFactory"}},
            nil,
        ))
    }

    if nil == instance.config.Database && nil == instance.config.DatabaseFactory {
        exception.Panic(exception.NewError(
            "the pgsql module is asked for the locker and has no database",
            map[string]any{"field": "ModuleConfig.Locker", "requires": "ModuleConfig.Database or ModuleConfig.DatabaseFactory"},
            nil,
        ))
    }

    registerLockerService(registrar, instance.config.Database, instance.config.DatabaseFactory, *instance.config.Locker)
}

var (
    _ applicationcontract.Module        = (*Module)(nil)
    _ applicationcontract.ServiceModule = (*Module)(nil)
)
