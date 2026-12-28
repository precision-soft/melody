# Messages

Move slow work, such as sending an email, to a worker behind RabbitMQ.

Start from the application of [Installation and first application](INSTALLATION.md).

## Write the message and its handler

A message is a Go type that says what happened. A handler does the work.

Create `mail/message.go`:

```go
package mail

import (
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodylogging "github.com/precision-soft/melody/v4/logging"
    melodyloggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    melodymessagebuscontract "github.com/precision-soft/melody/v4/messagebus/contract"
)

type OrderPlaced struct {
    Number int64  `json:"number"`
    Email  string `json:"email"`
}

func sendConfirmation(
    runtimeInstance melodycontainercontract.Runtime,
    message OrderPlaced,
    envelope melodymessagebuscontract.Envelope,
) error {
    melodylogging.LoggerMustFromRuntime(runtimeInstance).Info(
        "confirmation sent",
        melodyloggingcontract.Context{"order": message.Number},
    )

    return nil
}
```

A handler may run twice for one message, for example when a worker stops before it confirms the message. Write it so that the second run does no harm.

## Build the bus

Without `APP_AMQP_DSN` the handler runs at once, in the same process, which is enough for development. With it, the message goes to RabbitMQ and a worker runs the handler.

```bash
go get github.com/precision-soft/melody/integrations/amqp/v4@v4.0.0-rc.1
```

Create `mail/module.go`:

```go
package mail

import (
    nethttp "net/http"

    melodyamqp "github.com/precision-soft/melody/integrations/amqp/v4"
    melodyapplicationcontract "github.com/precision-soft/melody/v4/application/contract"
    melodyconfigcontract "github.com/precision-soft/melody/v4/config/contract"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodykernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
    melodymessagebus "github.com/precision-soft/melody/v4/messagebus"
    melodymessagebuscontract "github.com/precision-soft/melody/v4/messagebus/contract"
)

const (
    parameterAmqpDsn = "shop.amqp.dsn"
    transportName    = "mail"
)

func EnvironmentKeys() []melodyconfigcontract.EnvironmentKey {
    return []melodyconfigcontract.EnvironmentKey{
        {
            Key:       "APP_AMQP_DSN",
            Parameter: parameterAmqpDsn,
            Field:     "mail.EnvironmentKeys APP_AMQP_DSN",
            Secret:    true,
        },
    }
}

type Module struct {
    configuration melodyconfigcontract.Configuration
}

func NewModule(configuration melodyconfigcontract.Configuration) *Module {
    return &Module{configuration: configuration}
}

func (instance *Module) Name() string {
    return "mail"
}

func (instance *Module) Description() string {
    return "the messages of the shop"
}

func (instance *Module) RegisterServices(registrar melodyapplicationcontract.ServiceRegistrar) {
    locator := melodymessagebus.NewHandlerLocator()
    melodymessagebus.RegisterHandler(locator, sendConfirmation)
    handle := melodymessagebus.NewHandleMessageMiddleware(locator, melodymessagebus.HandleMiddlewareConfig{})

    routing := melodymessagebus.NewRouting()
    transports := make(map[string]melodymessagebuscontract.Transport)

    if dsn := instance.configuration.MustGet(parameterAmqpDsn).MustString(); "" != dsn {
        transport := newTransport(instance.configuration.Kernel().Namespace(), dsn)
        melodymessagebus.RouteType[OrderPlaced](routing, transportName, transport)
        transports[transportName] = transport
    }

    dispatchBus := melodymessagebus.NewManager(
        "dispatch",
        []melodymessagebuscontract.Middleware{melodymessagebus.NewSendMessageMiddleware(routing), handle},
        melodymessagebus.ManagerConfig{},
    )
    consumeBus := melodymessagebus.NewManager("consume", []melodymessagebuscontract.Middleware{handle}, melodymessagebus.ManagerConfig{})

    registerBus(registrar, melodymessagebus.ServiceBus, dispatchBus, melodycontainer.RegisterOptions{})
    registerBus(registrar, melodymessagebus.ServiceConsumeBus, consumeBus, melodycontainer.RegisterOptions{TypeRegistrationRelaxed: true})
    melodymessagebus.RegisterTransports(registrar, transports)
}

func newTransport(namespace string, dsn string) melodymessagebuscontract.Transport {
    registry := melodyamqp.NewMessageRegistry()
    melodyamqp.RegisterMessage[OrderPlaced](registry, "order_placed")

    provider := melodyamqp.NewProvider(namespace, melodyamqp.ProviderConfig{})

    return provider.NewTransport("shop_mail", registry, melodyamqp.FromDialer(provider.Dialer(dsn)), melodyamqp.TransportConfig{})
}

func registerBus(
    registrar melodyapplicationcontract.ServiceRegistrar,
    serviceName string,
    bus melodymessagebuscontract.Bus,
    options melodycontainercontract.RegisterOptions,
) {
    registrar.RegisterService(
        serviceName,
        func(resolver melodycontainercontract.Resolver) (melodymessagebuscontract.Bus, error) {
            return bus, nil
        },
        options,
    )
}

func (instance *Module) RegisterCliCommands(
    kernelInstance melodykernelcontract.Kernel,
    registrar melodyapplicationcontract.CliCommandRegistrar,
) {
    registrar.AddCliCommand(melodyapplicationcontract.CliCommandRegistration{
        Command: melodymessagebus.NewConsumeCommand(melodymessagebus.ConsumeCommandConfig{}),
    })
}

func (instance *Module) RegisterHttpRoutes(kernelInstance melodykernelcontract.Kernel) {
    melodyhttp.HandleJson(
        kernelInstance.HttpRouter(),
        "/orders",
        placeOrder,
        melodyhttpcontract.RouteOptions{Name: "order.place", Methods: []string{nethttp.MethodPost}},
        melodyhttp.JsonHandlerConfig{},
    )
}
```

Create `mail/order.go`:

```go
package mail

import (
    nethttp "net/http"

    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodymessagebus "github.com/precision-soft/melody/v4/messagebus"
    melodymessagebuscontract "github.com/precision-soft/melody/v4/messagebus/contract"
)

type placeOrderBody struct {
    Email string `json:"email" validate:"notBlank,email"`
}

func placeOrder(
    runtimeInstance melodycontainercontract.Runtime,
    request melodyhttpcontract.Request,
    body placeOrderBody,
) (melodyhttpcontract.Response, error) {
    _, dispatchErr := melodymessagebus.BusMustFromRuntime(runtimeInstance).Dispatch(
        runtimeInstance,
        OrderPlaced{Number: 1, Email: body.Email},
        melodymessagebuscontract.DispatchOptions{},
    )
    if nil != dispatchErr {
        return nil, dispatchErr
    }

    return melodyhttp.JsonResponse(nethttp.StatusAccepted, map[string]int64{"number": 1})
}
```

There are two buses. The first one sends a message to its transport. The worker uses the second one, which only runs handlers, so that a message it receives is not sent again.

Replace `main.go`:

```go
package main

import (
    "context"
    nethttp "net/http"

    "example.com/shop/mail"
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
    applicationConfig.EnvironmentKeys = mail.EnvironmentKeys()
    app := application.NewApplication(ctx, applicationConfig)

    app.RegisterModule(mail.NewModule(app.Configuration()))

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

## Try it in one process

```bash
go mod tidy
go run .
```

In a second terminal:

```bash
curl -X POST -H 'Content-Type: application/json' -d '{"email":"ana@example.com"}' http://localhost:8080/orders
grep 'confirmation sent' var/log/dev.log
```

## Try it with a worker

```bash
docker run -d --name shop-rabbitmq -p 127.0.0.1:5672:5672 rabbitmq:4
echo 'APP_AMQP_DSN=amqp://guest:guest@127.0.0.1:5672/' >> .env.local
go run .
```

In a second terminal, place an order again. The answer comes before the work is done. Then start the worker, which handles the waiting message:

```bash
curl -X POST -H 'Content-Type: application/json' -d '{"email":"ana@example.com"}' http://localhost:8080/orders
go run . melody:messagebus:consume --transport=mail --limit=1
```

In production, leave out `--limit` and keep the worker running as a service of its own. A handler that returns an error is tried again, 3 times by default. The tries come after 1, 2 and 4 seconds. After the last one the message goes to the queue `shop_mail.dlq`, where you can look at it. The log then warns that no failure transport is configured; with RabbitMQ the message is kept all the same.

## Do not lose a message

An order is saved in the database and its message goes to RabbitMQ. If the process stops between the two, the order exists and the email is never sent. The next guide, [Outbox](OUTBOX.md), closes this gap.

## Test it

Create `order_test.go`:

```go
package main

import (
    nethttp "net/http"
    "testing"
)

func TestOrder_IsAcceptedAndHandledInOneProcess(t *testing.T) {
    handler := newTestHandler(t)

    if answer := send(handler, nethttp.MethodPost, "/orders", `{"email":"ana@example.com"}`); nethttp.StatusAccepted != answer.Code {
        t.Fatalf("expected status 202, got %d: %s", answer.Code, answer.Body.String())
    }

    if answer := send(handler, nethttp.MethodPost, "/orders", `{"email":"ana"}`); nethttp.StatusBadRequest != answer.Code {
        t.Fatalf("expected status 400, got %d: %s", answer.Code, answer.Body.String())
    }
}
```

## Next

- [MESSAGEBUS.md](../package/MESSAGEBUS.md) covers retries and the middleware of a bus.
- The [amqp](../../../integrations/amqp/v4/README.md) module describes its settings.
