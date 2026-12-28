# Services and modules

Split the application into services that receive what they need, and choose how long each one lives.

Start from the application of [Installation and first application](INSTALLATION.md).

A service is a Go value the application builds once and hands to whoever asks. The container builds it when it is first needed and closes it when the application stops.

## Write the services

Plain Go types, with what they need as constructor arguments. Nothing in them knows about Melody.

Create `price/service.go`:

```go
package price

import (
    "context"
    "sync/atomic"
)

type Rates struct {
    closed atomic.Bool
}

func NewRates() *Rates {
    return &Rates{}
}

func (instance *Rates) InRon(euroCents int64) int64 {
    return euroCents * 5
}

func (instance *Rates) CloseWithContext(ctx context.Context) error {
    instance.closed.Store(true)

    return nil
}

type Calculator struct {
    rates *Rates
}

func NewCalculator(rates *Rates) *Calculator {
    return &Calculator{rates: rates}
}

func (instance *Calculator) Total(euroCents int64, quantity int64) int64 {
    return instance.rates.InRon(euroCents) * quantity
}

type Basket struct {
    calculator *Calculator
    total      int64
}

func NewBasket(calculator *Calculator) *Basket {
    return &Basket{calculator: calculator}
}

func (instance *Basket) Add(euroCents int64, quantity int64) {
    instance.total += instance.calculator.Total(euroCents, quantity)
}

func (instance *Basket) Total() int64 {
    return instance.total
}
```

A service that holds a connection or a file has the method `CloseWithContext`. The container calls it when the application stops, after it has closed everything that uses the service.

## Register them

`Rates` and `Calculator` are shared by all requests. `Basket` keeps the total of one request, so it is registered as a scoped service: each request gets its own.

Create `price/module.go`:

```go
package price

import (
    nethttp "net/http"

    melodyapplicationcontract "github.com/precision-soft/melody/v4/application/contract"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodykernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
)

type Module struct{}

func NewModule() *Module {
    return &Module{}
}

func (instance *Module) Name() string {
    return "price"
}

func (instance *Module) Description() string {
    return "the prices of the shop"
}

func (instance *Module) RegisterServices(registrar melodyapplicationcontract.ServiceRegistrar) {
    melodycontainer.MustRegisterType[*Rates](
        registrar,
        func(resolver melodycontainercontract.Resolver) (*Rates, error) {
            return NewRates(), nil
        },
        melodycontainer.RegisterOptions{},
    )

    melodycontainer.MustRegisterType[*Calculator](
        registrar,
        func(resolver melodycontainercontract.Resolver) (*Calculator, error) {
            rates, ratesErr := melodycontainer.FromResolverByType[*Rates](resolver.Runtime().Context(), resolver)
            if nil != ratesErr {
                return nil, ratesErr
            }

            return NewCalculator(rates), nil
        },
        melodycontainer.RegisterOptions{},
    )
}

func (instance *Module) RegisterScopedServices(registrar melodyapplicationcontract.ScopedServiceRegistrar) {
    melodycontainer.MustRegisterScopedType[*Basket](
        registrar,
        func(resolver melodycontainercontract.Resolver) (*Basket, error) {
            calculator, calculatorErr := melodycontainer.FromResolverByType[*Calculator](resolver.Runtime().Context(), resolver)
            if nil != calculatorErr {
                return nil, calculatorErr
            }

            return NewBasket(calculator), nil
        },
        melodycontainer.RegisterOptions{},
    )
}

func (instance *Module) RegisterHttpRoutes(kernelInstance melodykernelcontract.Kernel) {
    kernelInstance.HttpRouter().Handle(
        "/basket",
        showBasket,
        melodyhttpcontract.RouteOptions{Name: "basket", Methods: []string{nethttp.MethodGet}},
    )
}

func showBasket(
    runtimeInstance melodycontainercontract.Runtime,
    writer nethttp.ResponseWriter,
    request melodyhttpcontract.Request,
) (melodyhttpcontract.Response, error) {
    melodyruntime.MustFromRuntimeByType[*Basket](runtimeInstance).Add(100, 2)
    melodyruntime.MustFromRuntimeByType[*Basket](runtimeInstance).Add(50, 1)

    return melodyhttp.JsonResponse(
        nethttp.StatusOK,
        map[string]int64{"total": melodyruntime.MustFromRuntimeByType[*Basket](runtimeInstance).Total()},
    )
}
```

The compiler keeps the two kinds apart: a shared service cannot ask for a scoped one, because it would keep the data of one request for all the others.

Replace `main.go`:

```go
package main

import (
    "context"
    nethttp "net/http"

    "example.com/shop/price"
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

    app.RegisterModule(price.NewModule())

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

In a second terminal, run it twice:

```bash
curl http://localhost:8080/basket
curl http://localhost:8080/basket
```

```json
{"total":1250}
{"total":1250}
```

The second request starts from zero, because it has a basket of its own.

`go run . debug:container` lists the services.

## Test it

Create `basket_test.go`:

```go
package main

import (
    nethttp "net/http"
    "strings"
    "testing"

    "example.com/shop/price"
)

func TestBasket_EachRequestHasItsOwn(t *testing.T) {
    handler := newTestHandler(t)

    for range 2 {
        answer := send(handler, nethttp.MethodGet, "/basket", "")
        if nethttp.StatusOK != answer.Code || false == strings.Contains(answer.Body.String(), `"total":1250`) {
            t.Fatalf("expected a basket of its own, got %d: %s", answer.Code, answer.Body.String())
        }
    }
}

func TestCalculator_NeedsNoApplication(t *testing.T) {
    if 1000 != price.NewCalculator(price.NewRates()).Total(100, 2) {
        t.Fatal("expected the total in RON")
    }
}
```

## Next

[CONTAINER.md](../package/CONTAINER.md) covers several services of one type, replacing a service, and the order services are closed in.
