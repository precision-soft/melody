# Outbox

Save an order and its message in one transaction, so that neither exists without the other, and let a separate process send the message.

Start from the application of [Database](DATABASE.md) and add the `mail` folder of [Messages](MESSAGES.md).

If a process stops after it saves an order and before it sends the message, the email is never sent. With an outbox the message is a row in the same database, saved in the same transaction. A process of its own, the relay, reads the rows and sends them to RabbitMQ.

```bash
go get github.com/precision-soft/melody/integrations/amqp/v4@v4.0.0-rc.1
go get github.com/precision-soft/melody/integrations/outbox/v4@v4.0.0-rc.1
```

## Describe the outbox

The codec gives each message a name in the table. The module registers the store, which writes the rows, and the relay.

Create `mail/outbox.go`:

```go
package mail

import (
    "encoding/json"
    "fmt"

    melodybunorm "github.com/precision-soft/melody/integrations/bunorm/v4"
    melodyoutbox "github.com/precision-soft/melody/integrations/outbox/v4"
    melodyconfigcontract "github.com/precision-soft/melody/v4/config/contract"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/uptrace/bun"
)

const orderPlacedType = "order_placed"

type codec struct{}

func (instance codec) Encode(message any) (string, []byte, error) {
    if _, isOrderPlaced := message.(OrderPlaced); false == isOrderPlaced {
        return "", nil, fmt.Errorf("the outbox has no name for %T", message)
    }

    payload, encodeErr := json.Marshal(message)

    return orderPlacedType, payload, encodeErr
}

func (instance codec) Decode(typeName string, payload []byte) (any, error) {
    if orderPlacedType != typeName {
        return nil, fmt.Errorf("the outbox does not know the message %q", typeName)
    }

    var message OrderPlaced
    decodeErr := json.Unmarshal(payload, &message)

    return message, decodeErr
}

func NewOutboxStore(database *bun.DB) *melodyoutbox.Store {
    return melodyoutbox.NewStore(database, codec{}, melodyoutbox.StoreConfig{})
}

func NewOutboxModule(configuration melodyconfigcontract.Configuration) *melodyoutbox.Module {
    return melodyoutbox.NewModule(melodyoutbox.ModuleConfig{
        Store: func(resolver melodycontainercontract.Resolver) (*melodyoutbox.Store, error) {
            registry, registryErr := melodycontainer.FromResolver[*melodybunorm.ManagerRegistry](
                resolver.Runtime().Context(),
                resolver,
                melodybunorm.ServiceManagerRegistry,
            )
            if nil != registryErr {
                return nil, registryErr
            }

            database, databaseErr := registry.DefaultDatabase(resolver.Runtime())
            if nil != databaseErr {
                return nil, databaseErr
            }

            return NewOutboxStore(database), nil
        },
        Relay: func(resolver melodycontainercontract.Resolver) (*melodyoutbox.Relay, error) {
            store, storeErr := melodycontainer.FromResolver[*melodyoutbox.Store](
                resolver.Runtime().Context(),
                resolver,
                melodyoutbox.ServiceStore,
            )
            if nil != storeErr {
                return nil, storeErr
            }

            transport := newTransport(configuration.Kernel().Namespace(), configuration.MustGet(parameterAmqpDsn).MustString())

            return melodyoutbox.NewRelay(store, transport, codec{}, melodyoutbox.RelayConfig{}), nil
        },
    })
}
```

## Create the tables

The store knows the SQL of its own table.

Create `migration/outbox.go`:

```go
package migration

import (
    "context"

    "example.com/shop/mail"
    "github.com/uptrace/bun/migrate"
)

func init() {
    Migrations.Add(migrate.Migration{
        Name:    "20270101000002",
        Comment: "outbox",
        Up: func(ctx context.Context, migrator *migrate.Migrator, migration *migrate.Migration) error {
            statements, statementsErr := mail.NewOutboxStore(migrator.DB()).SchemaStatements()
            if nil != statementsErr {
                return statementsErr
            }

            return execute(ctx, migrator.DB(), append(statements, "CREATE TABLE shop_order (id BIGSERIAL PRIMARY KEY, email TEXT NOT NULL)")...)
        },
        Down: func(ctx context.Context, migrator *migrate.Migrator, migration *migrate.Migration) error {
            return execute(ctx, migrator.DB(), "DROP TABLE shop_order", "DROP TABLE melody_outbox")
        },
    })
}
```

## Save the order and its message

The handler no longer calls `Dispatch`. It adds the message to the outbox, in the transaction that saves the order.

Replace `mail/order.go`:

```go
package mail

import (
    nethttp "net/http"

    melodybunorm "github.com/precision-soft/melody/integrations/bunorm/v4"
    melodyoutbox "github.com/precision-soft/melody/integrations/outbox/v4"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/uptrace/bun"
)

type placeOrderBody struct {
    Email string `json:"email" validate:"notBlank,email"`
}

type orderRow struct {
    bun.BaseModel `bun:"table:shop_order"`

    Id    int64  `bun:"id,pk,autoincrement"`
    Email string `bun:"email"`
}

func placeOrder(
    runtimeInstance melodycontainercontract.Runtime,
    request melodyhttpcontract.Request,
    body placeOrderBody,
) (melodyhttpcontract.Response, error) {
    registry := melodyruntime.MustFromRuntime[*melodybunorm.ManagerRegistry](runtimeInstance, melodybunorm.ServiceManagerRegistry)
    database, databaseErr := registry.DefaultDatabase(runtimeInstance)
    if nil != databaseErr {
        return nil, databaseErr
    }

    store := melodyruntime.MustFromRuntime[*melodyoutbox.Store](runtimeInstance, melodyoutbox.ServiceStore)
    order := &orderRow{Email: body.Email}

    saveErr := melodybunorm.RunInTransaction(
        runtimeInstance,
        database,
        melodybunorm.TransactionOptions{},
        func(transactionRuntime melodycontainercontract.Runtime) error {
            executor := melodybunorm.Executor(transactionRuntime, database)
            if _, insertErr := executor.NewInsert().Model(order).Exec(transactionRuntime.Context()); nil != insertErr {
                return insertErr
            }

            return store.Enqueue(transactionRuntime, executor, OrderPlaced{Number: order.Id, Email: order.Email}, melodyoutbox.EnqueueOptions{})
        },
    )
    if nil != saveErr {
        return nil, saveErr
    }

    return melodyhttp.JsonResponse(nethttp.StatusAccepted, map[string]int64{"number": order.Id})
}
```

Replace `main.go`:

```go
package main

import (
    "context"
    nethttp "net/http"
    "slices"

    "example.com/shop/database"
    "example.com/shop/mail"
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
    applicationConfig.EnvironmentKeys = slices.Concat(database.EnvironmentKeys(), mail.EnvironmentKeys())
    app := application.NewApplication(ctx, applicationConfig)

    app.RegisterModule(database.NewModule())
    app.RegisterModule(product.NewModule())
    app.RegisterModule(mail.NewModule(app.Configuration()))
    app.RegisterModule(mail.NewOutboxModule(app.Configuration()))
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

The relay needs RabbitMQ. If it does not run yet, start it as in the [Messages](MESSAGES.md) guide, and keep its address in `.env.local`:

```dotenv
APP_AMQP_DSN=amqp://guest:guest@127.0.0.1:5672/
```

```bash
go mod tidy
go run . db:migrate
go run .
```

In a second terminal, place an order. Its message waits in the table until the relay runs:

```bash
curl -X POST -H 'Content-Type: application/json' -d '{"email":"ana@example.com"}' http://localhost:8080/orders
go run . melody:outbox:relay
```

In a third terminal, run the worker, which receives the message:

```bash
go run . melody:messagebus:consume --transport=mail --limit=1
```

Keep the relay running as a service of its own, beside the worker. While RabbitMQ is down the orders are still accepted, the rows wait, and the relay tries again. If the relay is killed, the rows it was sending are taken up again after 5 minutes. A message can then arrive twice, so its handler must bear a second run.

## Test it

This test needs no database, because a wrong body is refused before the order is saved. If you copied `order_test.go` from the Messages guide, replace it: without a database its order can no longer be saved.

Create `order_test.go`:

```go
package main

import (
    nethttp "net/http"
    "testing"
)

func TestOrder_RefusesAWrongAddress(t *testing.T) {
    answer := send(newTestHandler(t), nethttp.MethodPost, "/orders", `{"email":"ana"}`)

    if nethttp.StatusBadRequest != answer.Code {
        t.Fatalf("expected status 400, got %d: %s", answer.Code, answer.Body.String())
    }
}
```

## Next

The [outbox](../../../integrations/outbox/v4/README.md) module describes its settings, how to remove sent rows and what to do with a message that cannot be sent.
