package migrate

import (
    "github.com/precision-soft/melody/v4/cli/contract"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/uptrace/bun/migrate"
)

/* RegisterCommands builds the migration command family for one migration set, refusing a nil set; see the README. */
func RegisterCommands(
    migrations *migrate.Migrations,
    config CommandConfig,
) []contract.Command {
    if nil == migrations {
        exception.Panic(exception.NewError("bunorm migrate: migrations are nil at RegisterCommands", nil, nil))
    }

    return []contract.Command{
        NewInitializeCommand(migrations, config),
        NewMigrateCommand(migrations, config),
        NewRollbackCommand(migrations, config),
        NewStatusCommand(migrations, config),
        NewUnlockCommand(migrations, config),
        NewCreateCommand(migrations, config),
    }
}

/* RegisterContextCommands builds one command family per migration context; see the README. */
func RegisterContextCommands(
    contexts []ContextConfig,
    baseConfig CommandConfig,
) []contract.Command {
    validateContexts(contexts)

    commands := make([]contract.Command, 0, 6*len(contexts))

    for _, contextConfig := range contexts {
        commands = append(
            commands,
            RegisterCommands(contextConfig.Migrations, effectiveConfig(contextConfig, baseConfig))...,
        )
    }

    return commands
}
