# Routes and handlers

Answer different paths and methods, read what the client sent, group routes, and run code around every request.

Start from the application of [Installation and first application](INSTALLATION.md).

## Write the handlers

A handler receives the request and returns a response or an error. It does not write to the connection itself.

Create `order/handler.go`:

```go
package order

import (
    nethttp "net/http"
    "strconv"

    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
)

type createOrderBody struct {
    Email    string `json:"email" validate:"notBlank,email"`
    Quantity int    `json:"quantity" validate:"greaterThan=0,lessThan=101"`
}

func showOrder(
    runtimeInstance melodycontainercontract.Runtime,
    writer nethttp.ResponseWriter,
    request melodyhttpcontract.Request,
) (melodyhttpcontract.Response, error) {
    text, _ := request.Parameter("number")
    number, parseErr := strconv.Atoi(text)
    if nil != parseErr {
        return nil, melodyexception.BadRequest("the order number is a whole number")
    }

    return melodyhttp.JsonResponse(nethttp.StatusOK, map[string]int{"number": number})
}

func searchOrders(
    runtimeInstance melodycontainercontract.Runtime,
    writer nethttp.ResponseWriter,
    request melodyhttpcontract.Request,
) (melodyhttpcontract.Response, error) {
    text := request.HttpRequest().URL.Query().Get("text")

    return melodyhttp.JsonResponse(nethttp.StatusOK, map[string]string{"text": text})
}

func createOrder(
    runtimeInstance melodycontainercontract.Runtime,
    request melodyhttpcontract.Request,
    body createOrderBody,
) (melodyhttpcontract.Response, error) {
    return melodyhttp.JsonResponse(nethttp.StatusCreated, body)
}
```

- `request.Parameter("number")` reads the part of the path named `:number`.
- A handler registered with [`HandleJson`](../../http/typed_handler.go) receives its body decoded and validated. A body that is not JSON answers `400`, one sent as another type `415`, one that is too large `413`.
- An [`exception`](../../exception/http_exception_new.go) such as `BadRequest` sets the status and the message the client sees. Any other error answers `500`, and its detail goes to the log. In production the client sees no detail; with `MELODY_ENV=dev` the answer carries it.

## Run code around requests

A middleware wraps the next handler. This one adds a header to every response a handler returns; an error passes through it unchanged.

Create `order/middleware.go`:

```go
package order

import (
    nethttp "net/http"

    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
)

func shopVersion(next melodyhttpcontract.Handler) melodyhttpcontract.Handler {
    return func(
        runtimeInstance melodycontainercontract.Runtime,
        writer nethttp.ResponseWriter,
        request melodyhttpcontract.Request,
    ) (melodyhttpcontract.Response, error) {
        response, handlerErr := next(runtimeInstance, writer, request)
        if nil != handlerErr || nil == response {
            return response, handlerErr
        }

        response.Headers().Set("X-Shop-Version", "1")

        return response, nil
    }
}
```

## Register the routes

Routes that share the start of their path go in a group.

Create `order/module.go`:

```go
package order

import (
    nethttp "net/http"

    melodyapplicationcontract "github.com/precision-soft/melody/v4/application/contract"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodykernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
)

type Module struct{}

func NewModule() *Module {
    return &Module{}
}

func (instance *Module) Name() string {
    return "order"
}

func (instance *Module) Description() string {
    return "the orders of the shop"
}

func (instance *Module) RegisterHttpMiddlewares(
    kernelInstance melodykernelcontract.Kernel,
    registrar melodyapplicationcontract.HttpMiddlewareRegistrar,
) {
    registrar.Use(melodyapplicationcontract.MiddlewareRegistration{Middlewares: []melodyhttpcontract.Middleware{shopVersion}})
}

func (instance *Module) RegisterHttpRoutes(kernelInstance melodykernelcontract.Kernel) {
    orders := kernelInstance.HttpRouter().Group(melodyhttpcontract.GroupConfig{PathPrefix: "/orders", NamePrefix: "order."})

    orders.Handle("/search", searchOrders, melodyhttpcontract.RouteOptions{Name: "search", Methods: []string{nethttp.MethodGet}})
    orders.Handle("/:number", showOrder, melodyhttpcontract.RouteOptions{Name: "show", Methods: []string{nethttp.MethodGet}})

    melodyhttp.HandleJson(
        orders,
        "/",
        createOrder,
        melodyhttpcontract.RouteOptions{Name: "create", Methods: []string{nethttp.MethodPost}},
        melodyhttp.JsonHandlerConfig{},
    )
}
```

The order matters. `/orders/search` also matches `/orders/:number`, and the route registered first answers, so the exact path comes first.

Replace `main.go`:

```go
package main

import (
    "context"
    nethttp "net/http"

    "example.com/shop/order"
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
    app := application.NewApplication(ctx, applicationConfig)

    app.RegisterModule(order.NewModule())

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

```bash
go run .
```

In a second terminal:

```bash
curl -i http://localhost:8080/orders/12
curl 'http://localhost:8080/orders/search?text=tea'
curl http://localhost:8080/orders/abc
```

`go run . debug:router` prints every route, and `go run . debug:middleware` the order the middleware runs in.

## Test it

Create `order_test.go`:

```go
package main

import (
    nethttp "net/http"
    "strings"
    "testing"
)

func TestOrders(t *testing.T) {
    handler := newTestHandler(t)

    steps := []struct {
        name     string
        method   string
        path     string
        body     string
        status   int
        contains string
    }{
        {"shows an order", nethttp.MethodGet, "/orders/12", "", nethttp.StatusOK, "12"},
        {"searches", nethttp.MethodGet, "/orders/search?text=ceai+de+tei+%C8%99i+mu%C8%99e%C8%9Bel", "", nethttp.StatusOK, "ceai de tei și mușețel"},
        {"refuses a number that is none", nethttp.MethodGet, "/orders/abc", "", nethttp.StatusBadRequest, "whole number"},
        {"creates an order", nethttp.MethodPost, "/orders", `{"email":"ana@example.com","quantity":2}`, nethttp.StatusCreated, "ana@example.com"},
        {"refuses an address that is none", nethttp.MethodPost, "/orders", `{"email":"ana","quantity":2}`, nethttp.StatusBadRequest, "email"},
        {"refuses a broken body", nethttp.MethodPost, "/orders", `{"email":`, nethttp.StatusBadRequest, "invalid json"},
        {"refuses another method", nethttp.MethodDelete, "/orders/12", "", nethttp.StatusMethodNotAllowed, "method not allowed"},
    }

    for _, step := range steps {
        t.Run(step.name, func(t *testing.T) {
            answer := send(handler, step.method, step.path, step.body)

            if step.status != answer.Code || false == strings.Contains(answer.Body.String(), step.contains) {
                t.Fatalf("expected status %d with %q, got %d: %s", step.status, step.contains, answer.Code, answer.Body.String())
            }
        })
    }

    if "1" != send(handler, nethttp.MethodGet, "/orders/12", "").Header().Get("X-Shop-Version") {
        t.Fatal("expected the middleware's header")
    }
}
```

## Next

[HTTP.md](../package/HTTP.md) covers files, redirects, streams, rate limits, compression and cross-origin requests.
