package migrate

import (
    "regexp"

    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/uptrace/bun/migrate"
)

/* ContextConfig declares one migration context of a multi-database binary, its own migration set and command family; see the README. */
type ContextConfig struct {
    Name       string
    Migrations *migrate.Migrations
    Command    CommandConfig
}

/* ManagerName does not inherit the base pin: it defaults to the context name. */
func effectiveConfig(contextConfig ContextConfig, baseConfig CommandConfig) CommandConfig {
    resolved := contextConfig.Command

    if "" == resolved.ManagerRegistryServiceName {
        resolved.ManagerRegistryServiceName = baseConfig.ManagerRegistryServiceName
    }
    if "" == resolved.ManagerRegistryServiceName {
        resolved.ManagerRegistryServiceName = DefaultManagerRegistryServiceName
    }

    if "" == resolved.ManagerFlagName {
        resolved.ManagerFlagName = baseConfig.ManagerFlagName
    }
    if "" == resolved.ManagerFlagName {
        resolved.ManagerFlagName = DefaultManagerFlagName
    }

    if "" == resolved.CommandPrefix {
        basePrefix := baseConfig.CommandPrefix
        if "" == basePrefix {
            basePrefix = DefaultCommandPrefix
        }

        resolved.CommandPrefix = basePrefix + ":" + contextConfig.Name
    }

    if true == resolved.UnlockTimeout.IsAbsent() {
        resolved.UnlockTimeout = baseConfig.UnlockTimeout
    }

    if "" == resolved.CreateTemplatePath {
        resolved.CreateTemplatePath = baseConfig.CreateTemplatePath
    }

    if "" == resolved.ManagerName {
        resolved.ManagerName = contextConfig.Name
    }

    return resolved
}

/* a context name is typed in db:<name>:* and is the default manager name, so a space, a colon or upper case would make a family untypable or shadow another one */
var contextNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_\-]*$`)

func validateContexts(contexts []ContextConfig) {
    seen := make(map[string]bool, len(contexts))

    for _, contextConfig := range contexts {
        if "" == contextConfig.Name {
            exception.Panic(exception.NewError("migration context name is empty", nil, nil))
        }

        if false == contextNamePattern.MatchString(contextConfig.Name) {
            exception.Panic(
                exception.NewError(
                    "migration context name is not a lower-case ascii letter followed by lower-case ascii letters, digits, '_' or '-'",
                    exceptioncontract.Context{
                        "context": escapeControlCharacters(contextConfig.Name, false),
                    },
                    nil,
                ),
            )
        }

        if nil == contextConfig.Migrations {
            exception.Panic(
                exception.NewError(
                    "migration context migrations are nil",
                    exceptioncontract.Context{
                        "context": contextConfig.Name,
                    },
                    nil,
                ),
            )
        }

        if true == seen[contextConfig.Name] {
            exception.Panic(
                exception.NewError(
                    "duplicate migration context name",
                    exceptioncontract.Context{
                        "context": contextConfig.Name,
                    },
                    nil,
                ),
            )
        }

        seen[contextConfig.Name] = true
    }
}
