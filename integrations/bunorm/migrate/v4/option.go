package migrate

import (
    "time"

    "github.com/precision-soft/melody/integrations/bunorm/v4"
    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/exception"
)

/* The defaults a CommandConfig field takes when left out. */
const (
    DefaultManagerRegistryServiceName = bunorm.ServiceManagerRegistry
    DefaultManagerFlagName            = "manager"
    DefaultCommandPrefix              = "db"
)

/* MigrateForceFlagName is the migrate and rollback flag that runs past the marker of a migration that ran but was not recorded, or was rolled back but stayed recorded, clearing it, and the rollback flag that runs past a last group this binary does not register. */
const MigrateForceFlagName = "force"

const (
    ranNotRecordedMarkerNamePrefix          = "ranNotRecorded:"
    rolledBackStillRecordedMarkerNamePrefix = "rolledBackStillRecorded:"
)

type CommandConfig struct {
    ManagerRegistryServiceName string
    ManagerFlagName            string
    CommandPrefix              string

    /* ManagerName pins the registry manager these commands use when the --manager flag is absent; empty falls back to the registry default. */
    ManagerName string

    /* UnlockTimeout bounds the release of the migration lock after a run and the write of a ran-but-not-recorded marker, both detached from the command's context: 5s when left out, at least 1ms, unlimited refused. */
    UnlockTimeout bound.Duration

    /* CreateTemplatePath is the default of the create command's --template flag, a text/template file rendered against CreateTemplateData; empty writes bun's own template. A --template given on the run is the value. */
    CreateTemplatePath string
}

var commandConfigUnlockTimeoutRule = bound.Rule[time.Duration]{
    Name:    "CommandConfig.UnlockTimeout",
    Default: 5 * time.Second,
    Minimum: bound.TimeoutMinimum,
}

func mustResolveUnlockTimeout(config CommandConfig) time.Duration {
    unlockTimeout, unlockTimeoutErr := bound.Resolve(config.UnlockTimeout, commandConfigUnlockTimeoutRule)
    if nil != unlockTimeoutErr {
        exception.Panic(exception.FromError(unlockTimeoutErr))
    }

    return unlockTimeout.Value
}
