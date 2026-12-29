# Bun ORM integration

This directory contains **optional Bun ORM integrations** for Melody.

The integration is split into independent Go modules so consumers can depend only on what they need:

- Core (dialect-agnostic): [`./`](./)
- MySQL provider: [`../mysql/v2/`](../mysql/v2/)
- PostgreSQL provider: [`../pgsql/v2/`](../pgsql/v2/)

## What you get

- A dialect-agnostic **manager registry** ([`bunorm.ManagerRegistry`](./manager_registry.go)) that:
    - Caches managers **1:1** per provider definition ([`bunorm.ProviderDefinition`](./provider_definition.go)).
    - Supports **exactly one default** provider (error if multiple defaults).
    - Falls back to the **first** provider as default if none is marked.

- A [`bunorm.Manager`](./manager.go) that owns a single Bun database handle and exposes:
    - `Database() *bun.DB`
    - `Close() error`

## Connection parameters

A provider opens a database from an explicit [`bunorm.ConnectionParameters`](./connection_parameters.go) value (`Host`, `Port`, `Database`, `User`, `Password`) carried on the [`bunorm.ProviderDefinition`](./provider_definition.go) as its `Params` field — the caller reads those values from config/environment and passes them in, rather than handing the provider parameter *names* to resolve for itself. The example reads the values from the application's configuration, where every key of the `.env` artifacts is a parameter under its own name: melody never exports those keys to the process environment, so `os.Getenv` does not see them. `SafeContext()` returns the parameters with the password omitted, suitable for logging.

The [`bunorm.Provider`](./provider.go) contract is a single method:

```go
Open(params ConnectionParameters, logger loggingcontract.Logger) (*bun.DB, error)
```

`ConnectionParams` remains as a deprecated alias of `ConnectionParameters`.

## Install

### Core

```bash
go get github.com/precision-soft/melody/integrations/bunorm/v2@latest
```

### MySQL provider

```bash
go get github.com/precision-soft/melody/integrations/bunorm/mysql/v2@latest
```

### PostgreSQL provider

```bash
go get github.com/precision-soft/melody/integrations/bunorm/pgsql/v2@latest
```

## Usage

The pattern is:

1. Register a [`*bunorm.ManagerRegistry`](./manager_registry.go) service (explicit id).
2. Register **only** the default [`*bunorm.Manager`](./manager.go) as a service that can be autowired by type.
3. Consume [`*bunorm.Manager`](./manager.go) (default) in your services/handlers.
4. Optionally, resolve the registry and request a named manager when you need a non-default database.

### Service registration example

```go
package main

import (
    "time"

    bunmysql "github.com/precision-soft/melody/integrations/bunorm/mysql/v2"
    "github.com/precision-soft/melody/integrations/bunorm/v2"
    "github.com/precision-soft/melody/v2/application"
    "github.com/precision-soft/melody/v2/config"
    "github.com/precision-soft/melody/v2/container"
    containercontract "github.com/precision-soft/melody/v2/container/contract"
    "github.com/precision-soft/melody/v2/logging"
)

const (
    ServiceManagerRegistryId = "service.database.manager.registry"
    ServiceManagerDefaultId  = "service.database.manager.default"

    ManagerPrimaryName = "primary"
    ManagerAdminName   = "admin"
)

func RegisterDatabaseServices(app *application.Application) {
    app.RegisterService(
        ServiceManagerRegistryId,
        func(resolver containercontract.Resolver) (*bunorm.ManagerRegistry, error) {
            configuration := config.ConfigMustFromResolver(resolver)

            return bunorm.NewManagerRegistry(
                logging.LoggerMustFromResolver(resolver),
                bunorm.ProviderDefinition{
                    Name: ManagerPrimaryName,
                    Provider: bunmysql.NewProvider().
                        WithPoolConfig(
                            bunmysql.NewPoolConfig(
                                25,
                                5,
                                300*time.Second,
                                60*time.Second,
                            ),
                        ).
                        WithTimeoutConfig(
                            bunmysql.NewTimeoutConfig(
                                10*time.Second,
                                30*time.Second,
                                30*time.Second,
                            ),
                        ),
                    Params: bunorm.ConnectionParameters{
                        Host:     configuration.MustGet("DB_HOST").MustString(),
                        Port:     configuration.MustGet("DB_PORT").MustString(),
                        Database: configuration.MustGet("DB_DATABASE").MustString(),
                        User:     configuration.MustGet("DB_USER").MustString(),
                        Password: configuration.MustGet("DB_PASSWORD").MustString(),
                    },
                    IsDefault: true,
                },
                bunorm.ProviderDefinition{
                    Name:     ManagerAdminName,
                    Provider: bunmysql.NewProvider(),
                    Params: bunorm.ConnectionParameters{
                        Host:     configuration.MustGet("ADMIN_DB_HOST").MustString(),
                        Port:     configuration.MustGet("ADMIN_DB_PORT").MustString(),
                        Database: configuration.MustGet("ADMIN_DB_DATABASE").MustString(),
                        User:     configuration.MustGet("ADMIN_DB_USER").MustString(),
                        Password: configuration.MustGet("ADMIN_DB_PASSWORD").MustString(),
                    },
                },
            )
        },
    )

    app.RegisterService(
        ServiceManagerDefaultId,
        func(resolver containercontract.Resolver) (*bunorm.Manager, error) {
            registry := container.MustFromResolver[*bunorm.ManagerRegistry](
                resolver,
                ServiceManagerRegistryId,
            )

            return registry.DefaultManager()
        },
    )
}
```

[`NewManagerRegistry`](./manager_registry.go) takes a `logging/contract.Logger` as its first argument (it is handed to every `Provider.Open`), then the provider definitions as variadic values. It fails with `ErrLoggerIsRequired` on a nil logger and `ErrNoProviderDefinitions` when no definition is given.

### Consuming the default database

```go
package main

import (
    "github.com/precision-soft/melody/integrations/bunorm/v2"
)

type ApiService struct {
    databaseManager *bunorm.Manager
}

func NewApiService(databaseManager *bunorm.Manager) *ApiService {
    return &ApiService{
        databaseManager: databaseManager,
    }
}

func (instance *ApiService) Database() {
    database := instance.databaseManager.Database()
    _ = database
}
```

### Consuming a non-default database

```go
package main

func main() {
    registry := container.MustFromResolver[*bunorm.ManagerRegistry](resolver, ServiceManagerRegistryId)
    adminManager := registry.MustManager(ManagerAdminName)
    adminDatabase := adminManager.Database()
    _ = adminDatabase
}
```

## Dialect providers

- MySQL provider: [`../mysql/v2/`](../mysql/v2/)
- PostgreSQL provider: [`../pgsql/v2/`](../pgsql/v2/)

Each dialect module implements [`bunorm.Provider`](./provider.go) and is responsible for:

- Applying the [`bunorm.ConnectionParameters`](./connection_parameters.go) the registry hands it.
- Building the driver connector.
- Constructing a Bun database handle with the correct dialect.
- Performing an initial `PingContext`, failing fast on an error unless a `RetryConfig` retries a transient one with backoff.

## Advanced connector customization

The dialect providers expose an optional *post-build hook* that allows userland to alter driver configuration beyond what the provider exposes via typed config structs.

The hook is configured via a provider option passed to the provider constructor:

- MySQL: [`mysql.WithPostBuildHook`](../mysql/v2/provider_option.go) using [`mysql.PostBuildHook`](../mysql/v2/post_build_hook.go)
- PostgreSQL: [`pgsql.WithPostBuildHook`](../pgsql/v2/provider_option.go) using [`pgsql.PostBuildHook`](../pgsql/v2/post_build_hook.go)

The hook is executed during provider open, after Melody defaults and typed configs are applied, and before establishing the SQL connection.

## Enhancements

Read/write splitting, encrypted columns and an audit trail ship in the **v3 binding alone** — no `split.go`, `encrypt/` or `audit/` exists outside `integrations/bunorm/v3`, so nothing here can be reached from this module. They are documented where they live: read/write splitting in [`v3/README.md`](../v3/README.md), field encryption in [`v3/encrypt/README.md`](../v3/encrypt/README.md), and the audit trail in [`v3/audit/README.md`](../v3/audit/README.md).
