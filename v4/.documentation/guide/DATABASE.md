# Database

Keep products in PostgreSQL: connect, create the table with a migration, read and write rows, and use a transaction.

Start from the application of [Installation and first application](INSTALLATION.md).

Melody uses [Bun](https://bun.uptrace.dev) for SQL. MySQL works the same way, with the `bunorm/mysql/v4` module instead of `bunorm/pgsql/v4`.

## Start a database and add the modules

```bash
docker run -d --name shop-postgres -e POSTGRES_DB=shop -e POSTGRES_USER=shop -e POSTGRES_PASSWORD=shop -p 127.0.0.1:5432:5432 postgres:17
go get github.com/precision-soft/melody/integrations/bunorm/v4@v4.0.0-rc.1
go get github.com/precision-soft/melody/integrations/bunorm/pgsql/v4@v4.0.0-rc.1
go get github.com/precision-soft/melody/integrations/bunorm/migrate/v4@v4.0.0-rc.1
```

Put the connection in `.env.local`, which is not in version control:

```dotenv
APP_DATABASE_HOST=127.0.0.1
APP_DATABASE_PASSWORD=shop
APP_DATABASE_INSECURE=true
```

`APP_DATABASE_INSECURE=true` connects without TLS. It is for a database on your own machine. Leave it out everywhere else.

## Connect

Create `database/module.go`:

```go
package database

import (
    melodybunorm "github.com/precision-soft/melody/integrations/bunorm/v4"
    melodypgsql "github.com/precision-soft/melody/integrations/bunorm/pgsql/v4"
    melodyapplicationcontract "github.com/precision-soft/melody/v4/application/contract"
    melodyconfig "github.com/precision-soft/melody/v4/config"
    melodyconfigcontract "github.com/precision-soft/melody/v4/config/contract"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodylogging "github.com/precision-soft/melody/v4/logging"
)

const (
    parameterHost     = "shop.database.host"
    parameterPassword = "shop.database.password"
    parameterInsecure = "shop.database.insecure"
)

func EnvironmentKeys() []melodyconfigcontract.EnvironmentKey {
    return []melodyconfigcontract.EnvironmentKey{
        {
            Key:       "APP_DATABASE_HOST",
            Parameter: parameterHost,
            Field:     "database.EnvironmentKeys APP_DATABASE_HOST",
            Default:   "127.0.0.1",
        },
        {
            Key:       "APP_DATABASE_PASSWORD",
            Parameter: parameterPassword,
            Field:     "database.EnvironmentKeys APP_DATABASE_PASSWORD",
            Secret:    true,
        },
        {
            Key:       "APP_DATABASE_INSECURE",
            Parameter: parameterInsecure,
            Field:     "database.EnvironmentKeys APP_DATABASE_INSECURE",
            Default:   "false",
            Rule:      melodyconfig.SwitchKeyRule(),
        },
    }
}

type Module struct{}

func NewModule() *Module {
    return &Module{}
}

func (instance *Module) Name() string {
    return "database"
}

func (instance *Module) Description() string {
    return "the database of the shop"
}

func (instance *Module) RegisterServices(registrar melodyapplicationcontract.ServiceRegistrar) {
    registrar.RegisterService(
        melodybunorm.ServiceManagerRegistry,
        func(resolver melodycontainercontract.Resolver) (*melodybunorm.ManagerRegistry, error) {
            ctx := resolver.Runtime().Context()
            configuration := melodyconfig.ConfigMustFromResolver(ctx, resolver)

            insecure, insecureErr := configuration.MustGet(parameterInsecure).Bool()
            if nil != insecureErr {
                return nil, insecureErr
            }

            return melodybunorm.NewManagerRegistry(
                []melodybunorm.ProviderDefinition{
                    {
                        Name:     "shop",
                        Provider: melodypgsql.NewProvider(melodypgsql.ProviderConfig{Insecure: insecure}),
                        Parameters: melodybunorm.ConnectionParameters{
                            Host:     configuration.MustGet(parameterHost).MustString(),
                            Port:     "5432",
                            Database: "shop",
                            User:     "shop",
                            Password: configuration.MustGet(parameterPassword).MustString(),
                        },
                        IsDefault: true,
                    },
                },
                melodybunorm.ManagerRegistryConfig{Logger: melodylogging.LoggerMustFromResolver(ctx, resolver)},
            )
        },
        melodycontainer.RegisterOptions{},
    )
}
```

Nothing connects at start. The registry opens the connection when it is first used, keeps a pool, and closes it when the application stops.

## Create the table

A migration is a change of the schema that runs once.

Create `migration/product.go`:

```go
package migration

import (
    "context"

    "github.com/uptrace/bun"
    "github.com/uptrace/bun/migrate"
)

var Migrations = migrate.NewMigrations()

func init() {
    Migrations.Add(migrate.Migration{
        Name:    "20270101000001",
        Comment: "product",
        Up: func(ctx context.Context, migrator *migrate.Migrator, migration *migrate.Migration) error {
            return execute(ctx, migrator.DB(), "CREATE TABLE product (id BIGSERIAL PRIMARY KEY, name TEXT NOT NULL UNIQUE, stock BIGINT NOT NULL)")
        },
        Down: func(ctx context.Context, migrator *migrate.Migrator, migration *migrate.Migration) error {
            return execute(ctx, migrator.DB(), "DROP TABLE product")
        },
    })
}

/* execute runs the statements in one transaction: when one fails, none of them stays */
func execute(ctx context.Context, database *bun.DB, statements ...string) error {
    return database.RunInTx(ctx, nil, func(ctx context.Context, transaction bun.Tx) error {
        for _, statement := range statements {
            if _, executeErr := transaction.ExecContext(ctx, statement); nil != executeErr {
                return executeErr
            }
        }

        return nil
    })
}
```

A migration that fails stays pending: correct it and run `db:migrate` again. Do not run `db:rollback` for it, because that undoes the last group that succeeded. MySQL commits each change of the schema at once, so there keep one statement in a migration.

## Read and write

Create `product/repository.go`:

```go
package product

import (
    "slices"

    melodypgsql "github.com/precision-soft/melody/integrations/bunorm/pgsql/v4"
    melodybunorm "github.com/precision-soft/melody/integrations/bunorm/v4"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    "github.com/uptrace/bun"
)

type Product struct {
    bun.BaseModel `bun:"table:product"`

    Id    int64  `bun:"id,pk,autoincrement" json:"id"`
    Name  string `bun:"name" json:"name"`
    Stock int64  `bun:"stock" json:"stock"`
}

type Repository struct {
    registry *melodybunorm.ManagerRegistry
}

func NewRepository(registry *melodybunorm.ManagerRegistry) *Repository {
    return &Repository{registry: registry}
}

func (instance *Repository) All(runtimeInstance melodycontainercontract.Runtime) ([]Product, error) {
    database, openErr := instance.registry.DefaultDatabase(runtimeInstance)
    if nil != openErr {
        return nil, openErr
    }

    products := make([]Product, 0)
    selectErr := database.NewSelect().Model(&products).Order("id").Scan(runtimeInstance.Context())

    return products, selectErr
}

func (instance *Repository) Add(runtimeInstance melodycontainercontract.Runtime, product *Product) error {
    database, openErr := instance.registry.DefaultDatabase(runtimeInstance)
    if nil != openErr {
        return openErr
    }

    _, insertErr := database.NewInsert().Model(product).Exec(runtimeInstance.Context())

    if true == melodypgsql.IsDuplicateKey(insertErr) {
        return melodyexception.Conflict("a product with this name already exists")
    }

    return insertErr
}

func (instance *Repository) Move(runtimeInstance melodycontainercontract.Runtime, from int64, to int64, quantity int64) error {
    database, openErr := instance.registry.DefaultDatabase(runtimeInstance)
    if nil != openErr {
        return openErr
    }

    return melodybunorm.RunInTransaction(
        runtimeInstance,
        database,
        melodybunorm.TransactionOptions{},
        func(transactionRuntime melodycontainercontract.Runtime) error {
            executor := melodybunorm.Executor(transactionRuntime, database)

            changes := []struct{ id, quantity int64 }{{from, -quantity}, {to, quantity}}
            if from > to {
                slices.Reverse(changes)
            }

            for _, change := range changes {
                result, updateErr := executor.NewUpdate().
                    Model((*Product)(nil)).
                    Set("stock = stock + ?", change.quantity).
                    Where("id = ? AND stock + ? >= 0", change.id, change.quantity).
                    Exec(transactionRuntime.Context())
                if nil != updateErr {
                    return updateErr
                }

                changed, changedErr := result.RowsAffected()
                if nil != changedErr {
                    return changedErr
                }
                if 0 == changed {
                    return melodyexception.Conflict("a product does not exist or has too little stock")
                }
            }

            return nil
        },
    )
}
```

`RunInTransaction` commits when the function returns `nil` and undoes everything when it returns an error. In `Move`, the first product keeps its stock when the second one does not exist. The rows change in the order of their ids, so two moves in opposite directions wait for each other and do not block each other for good.

Create `product/module.go`:

```go
package product

import (
    nethttp "net/http"

    melodybunorm "github.com/precision-soft/melody/integrations/bunorm/v4"
    melodyapplicationcontract "github.com/precision-soft/melody/v4/application/contract"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodykernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
)

type createBody struct {
    Name  string `json:"name" validate:"notBlank"`
    Stock int64  `json:"stock" validate:"greaterThan=-1"`
}

type moveBody struct {
    From     int64 `json:"from" validate:"greaterThan=0"`
    To       int64 `json:"to" validate:"greaterThan=0"`
    Quantity int64 `json:"quantity" validate:"greaterThan=0"`
}

type Module struct{}

func NewModule() *Module {
    return &Module{}
}

func (instance *Module) Name() string {
    return "product"
}

func (instance *Module) Description() string {
    return "the products of the shop"
}

func (instance *Module) RegisterServices(registrar melodyapplicationcontract.ServiceRegistrar) {
    melodycontainer.MustRegisterType[*Repository](
        registrar,
        func(resolver melodycontainercontract.Resolver) (*Repository, error) {
            registry, registryErr := melodycontainer.FromResolver[*melodybunorm.ManagerRegistry](
                resolver.Runtime().Context(),
                resolver,
                melodybunorm.ServiceManagerRegistry,
            )
            if nil != registryErr {
                return nil, registryErr
            }

            return NewRepository(registry), nil
        },
        melodycontainer.RegisterOptions{},
    )
}

func (instance *Module) RegisterHttpRoutes(kernelInstance melodykernelcontract.Kernel) {
    products := kernelInstance.HttpRouter().Group(melodyhttpcontract.GroupConfig{PathPrefix: "/products", NamePrefix: "product."})

    products.Handle("/", list, melodyhttpcontract.RouteOptions{Name: "list", Methods: []string{nethttp.MethodGet}})
    melodyhttp.HandleJson(
        products,
        "/",
        create,
        melodyhttpcontract.RouteOptions{Name: "create", Methods: []string{nethttp.MethodPost}},
        melodyhttp.JsonHandlerConfig{},
    )
    melodyhttp.HandleJson(
        products,
        "/move",
        move,
        melodyhttpcontract.RouteOptions{Name: "move", Methods: []string{nethttp.MethodPost}},
        melodyhttp.JsonHandlerConfig{},
    )
}

func list(
    runtimeInstance melodycontainercontract.Runtime,
    writer nethttp.ResponseWriter,
    request melodyhttpcontract.Request,
) (melodyhttpcontract.Response, error) {
    products, productsErr := melodyruntime.MustFromRuntimeByType[*Repository](runtimeInstance).All(runtimeInstance)
    if nil != productsErr {
        return nil, productsErr
    }

    return melodyhttp.JsonResponse(nethttp.StatusOK, products)
}

func create(runtimeInstance melodycontainercontract.Runtime, request melodyhttpcontract.Request, body createBody) (melodyhttpcontract.Response, error) {
    product := &Product{Name: body.Name, Stock: body.Stock}
    if addErr := melodyruntime.MustFromRuntimeByType[*Repository](runtimeInstance).Add(runtimeInstance, product); nil != addErr {
        return nil, addErr
    }

    return melodyhttp.JsonResponse(nethttp.StatusCreated, product)
}

func move(runtimeInstance melodycontainercontract.Runtime, request melodyhttpcontract.Request, body moveBody) (melodyhttpcontract.Response, error) {
    if moveErr := melodyruntime.MustFromRuntimeByType[*Repository](runtimeInstance).Move(runtimeInstance, body.From, body.To, body.Quantity); nil != moveErr {
        return nil, moveErr
    }

    return melodyhttp.JsonResponse(nethttp.StatusOK, map[string]bool{"moved": true})
}
```

Replace `main.go`:

```go
package main

import (
    "context"
    nethttp "net/http"

    "example.com/shop/database"
    "example.com/shop/migration"
    "example.com/shop/product"
    bunormmigrate "github.com/precision-soft/melody/integrations/bunorm/migrate/v4"
    "github.com/precision-soft/melody/v4/application"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
)

func main() {
    ctx, stop := application.NewSignalContext()
    defer stop()

    newApplication(ctx, application.ApplicationConfig{}).Run()
}

func newApplication(ctx context.Context, applicationConfig application.ApplicationConfig) *application.Application {
    applicationConfig.EnvironmentKeys = database.EnvironmentKeys()
    app := application.NewApplication(ctx, applicationConfig)

    app.RegisterModule(database.NewModule())
    app.RegisterModule(product.NewModule())
    app.RegisterModule(bunormmigrate.NewModule(bunormmigrate.ModuleConfig{Migrations: migration.Migrations}))

    app.RegisterHttpRoute(
        "/health",
        healthHandler,
        melodyhttpcontract.RouteOptions{Name: "health", Methods: []string{nethttp.MethodGet}},
    )

    return app
}

func healthHandler(
    runtimeInstance melodycontainercontract.Runtime,
    writer nethttp.ResponseWriter,
    request melodyhttpcontract.Request,
) (melodyhttpcontract.Response, error) {
    return melodyhttp.JsonResponse(nethttp.StatusOK, map[string]string{"status": "ok"})
}
```

## Try it

Create Bun's own tables, then run the migrations. `db:init` is needed once per database, `db:migrate` at every deploy.

```bash
go mod tidy
go run . db:init
go run . db:migrate
go run .
```

In a second terminal:

```bash
curl -X POST -H 'Content-Type: application/json' -d '{"name":"tea","stock":5}' http://localhost:8080/products
curl -X POST -H 'Content-Type: application/json' -d '{"name":"honey","stock":0}' http://localhost:8080/products
curl -X POST -H 'Content-Type: application/json' -d '{"from":1,"to":2,"quantity":3}' http://localhost:8080/products/move
curl http://localhost:8080/products
```

```json
[{"id":1,"name":"tea","stock":2},{"id":2,"name":"honey","stock":3}]
```

This is the answer to the last command. The first two answer the product they created, the third `{"moved":true}`.

Move 3 again: the answer is `409` and no stock changes. Add a second product named `tea`: the answer is `409` too, because the repository turns the database's error into one the client understands. `go run . db:status` shows which migrations ran, and `go run . db:rollback` undoes the last group that succeeded, with the data in its tables.

## Test it

This test needs no database, because a wrong body is refused before the repository is called.

Create `product_test.go`:

```go
package main

import (
    nethttp "net/http"
    "testing"
)

func TestProduct_RefusesANegativeStock(t *testing.T) {
    answer := send(newTestHandler(t), nethttp.MethodPost, "/products", `{"name":"tea","stock":-1}`)

    if nethttp.StatusBadRequest != answer.Code {
        t.Fatalf("expected status 400, got %d: %s", answer.Code, answer.Body.String())
    }
}
```

## Next

The [bunorm module](../../../integrations/bunorm/v4/README.md) covers several databases, read replicas, encrypted columns and an audit trail.
