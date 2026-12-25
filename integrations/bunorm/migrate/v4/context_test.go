package migrate

import (
    "testing"
    "time"

    "github.com/uptrace/bun/migrate"

    "github.com/precision-soft/melody/v4/bound"
)

func assertPanics(t *testing.T, callback func()) {
    t.Helper()

    defer func() {
        if recovered := recover(); nil == recovered {
            t.Fatalf("expected a panic")
        }
    }()

    callback()
}

func TestEffectiveConfig_DerivesPrefixAndManagerFromTheContextName(t *testing.T) {
    resolved := effectiveConfig(ContextConfig{Name: "payment"}, CommandConfig{})

    if "db:payment" != resolved.CommandPrefix {
        t.Fatalf("expected the derived prefix, got: %s", resolved.CommandPrefix)
    }

    if "payment" != resolved.ManagerName {
        t.Fatalf("expected the manager to default to the context name, got: %s", resolved.ManagerName)
    }

    defaults := resolvedDefaultOptions
    if defaults.ManagerRegistryServiceName != resolved.ManagerRegistryServiceName {
        t.Fatalf("expected the default registry service id, got: %s", resolved.ManagerRegistryServiceName)
    }

    if defaults.ManagerFlagName != resolved.ManagerFlagName {
        t.Fatalf("expected the default manager flag name, got: %s", resolved.ManagerFlagName)
    }
}

func TestEffectiveConfig_InheritsFromBaseOptions(t *testing.T) {
    base := CommandConfig{
        ManagerRegistryServiceName: "service.database.registry.custom",
        ManagerFlagName:            "database",
        CommandPrefix:              "orm",
    }

    resolved := effectiveConfig(ContextConfig{Name: "apiaccess"}, base)

    if "service.database.registry.custom" != resolved.ManagerRegistryServiceName {
        t.Fatalf("expected the base registry service id, got: %s", resolved.ManagerRegistryServiceName)
    }

    if "database" != resolved.ManagerFlagName {
        t.Fatalf("expected the base manager flag name, got: %s", resolved.ManagerFlagName)
    }

    if "orm:apiaccess" != resolved.CommandPrefix {
        t.Fatalf("expected the base-derived prefix, got: %s", resolved.CommandPrefix)
    }
}

func TestEffectiveConfig_ExplicitContextOptionsWin(t *testing.T) {
    contextConfig := ContextConfig{
        Name: "platform",
        Command: CommandConfig{
            ManagerRegistryServiceName: "service.database.registry.platform",
            CommandPrefix:              "platform-db",
            ManagerName:                "platform-primary",
        },
    }

    resolved := effectiveConfig(contextConfig, CommandConfig{CommandPrefix: "orm"})

    if "service.database.registry.platform" != resolved.ManagerRegistryServiceName {
        t.Fatalf("expected the explicit registry service id, got: %s", resolved.ManagerRegistryServiceName)
    }

    if "platform-db" != resolved.CommandPrefix {
        t.Fatalf("expected the explicit prefix, got: %s", resolved.CommandPrefix)
    }

    if "platform-primary" != resolved.ManagerName {
        t.Fatalf("expected the explicit manager name, got: %s", resolved.ManagerName)
    }
}

func TestValidateContexts_PanicsOnEmptyName(t *testing.T) {
    assertPanics(t, func() {
        validateContexts([]ContextConfig{{Name: "", Migrations: migrate.NewMigrations()}})
    })
}

func TestValidateContexts_PanicsOnNilMigrations(t *testing.T) {
    assertPanics(t, func() {
        validateContexts([]ContextConfig{{Name: "payment"}})
    })
}

func TestValidateContexts_PanicsOnDuplicateName(t *testing.T) {
    assertPanics(t, func() {
        validateContexts([]ContextConfig{
            {Name: "payment", Migrations: migrate.NewMigrations()},
            {Name: "payment", Migrations: migrate.NewMigrations()},
        })
    })
}

func TestValidateContexts_PanicsOnANameOutsideTheGrammar(t *testing.T) {
    for _, name := range []string{"a b", "x:migrate", "Payment", "1archive", "_archive", "-archive", "archive\n", "arch\u00efve"} {
        assertPanics(t, func() {
            validateContexts([]ContextConfig{{Name: name, Migrations: migrate.NewMigrations()}})
        })
    }

    validateContexts([]ContextConfig{
        {Name: "archive", Migrations: migrate.NewMigrations()},
        {Name: "platform_primary-2", Migrations: migrate.NewMigrations()},
    })
}

func TestValidateContexts_AcceptsDistinctContexts(t *testing.T) {
    validateContexts([]ContextConfig{
        {Name: "platform", Migrations: migrate.NewMigrations()},
        {Name: "payment", Migrations: migrate.NewMigrations()},
    })
}

func TestEffectiveConfig_ManagerNameDoesNotInheritTheBasePin(t *testing.T) {
    resolved := effectiveConfig(
        ContextConfig{Name: "analytics"},
        CommandConfig{ManagerName: "main"},
    )

    if "analytics" != resolved.ManagerName {
        t.Fatalf("expected the context name (not the inherited base pin), got %q", resolved.ManagerName)
    }
}

func TestEffectiveConfig_ManagerNameFallsBackToTheContextName(t *testing.T) {
    resolved := effectiveConfig(ContextConfig{Name: "reporting"}, CommandConfig{})

    if "reporting" != resolved.ManagerName {
        t.Fatalf("expected the context name as the default manager, got %q", resolved.ManagerName)
    }
}

func TestEffectiveConfig_ContextManagerNameBeatsTheBasePin(t *testing.T) {
    resolved := effectiveConfig(
        ContextConfig{Name: "erp", Command: CommandConfig{ManagerName: "erp_database"}},
        CommandConfig{ManagerName: "primary"},
    )

    if "erp_database" != resolved.ManagerName {
        t.Fatalf("expected the per-context pin to win, got %q", resolved.ManagerName)
    }
}

func TestEffectiveConfig_TheUnlockTimeoutInheritsFromTheBaseUnlessTheContextSetsIt(t *testing.T) {
    baseConfig := CommandConfig{UnlockTimeout: bound.Of(2 * time.Second)}

    inherited := effectiveConfig(ContextConfig{Name: "billing", Migrations: migrate.NewMigrations()}, baseConfig)
    if bound.Of(2*time.Second) != inherited.UnlockTimeout {
        t.Fatalf("expected the base unlock timeout inherited, got %s", inherited.UnlockTimeout)
    }

    own := effectiveConfig(ContextConfig{Name: "billing", Migrations: migrate.NewMigrations(), Command: CommandConfig{UnlockTimeout: bound.Of(3 * time.Second)}}, baseConfig)
    if bound.Of(3*time.Second) != own.UnlockTimeout {
        t.Fatalf("expected the context's own unlock timeout to win, got %s", own.UnlockTimeout)
    }
}

func TestEffectiveConfig_TheCreateTemplatePathInheritsFromTheBaseUnlessTheContextSetsIt(t *testing.T) {
    baseConfig := CommandConfig{CreateTemplatePath: "migrations/base.tmpl"}

    if inherited := effectiveConfig(ContextConfig{Name: "billing", Migrations: migrate.NewMigrations()}, baseConfig); "migrations/base.tmpl" != inherited.CreateTemplatePath {
        t.Fatalf("expected the base template inherited, got %q", inherited.CreateTemplatePath)
    }

    own := effectiveConfig(ContextConfig{Name: "billing", Migrations: migrate.NewMigrations(), Command: CommandConfig{CreateTemplatePath: "migrations/billing.tmpl"}}, baseConfig)
    if "migrations/billing.tmpl" != own.CreateTemplatePath {
        t.Fatalf("expected the context's own template kept, got %q", own.CreateTemplatePath)
    }
}
