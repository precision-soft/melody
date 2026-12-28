# Tests

Test the application without a port or a network: through its routes, and with a real service replaced by a fake one.

Start from the application of [Installation and first application](INSTALLATION.md).

## Two kinds of tests

- A service is a plain Go type, so test it with plain Go: call its constructor and its methods.
- A route needs the application. `newTestHandler`, from the installation guide, starts it in memory with settings of its own, and `send` calls a route.

This guide adds the third case: a route that uses a service you do not want in a test, such as a call to another company's API.

## Give the service an interface

Create `weather/module.go`:

```go
package weather

import (
    "context"
    "fmt"
    nethttp "net/http"

    melodyapplicationcontract "github.com/precision-soft/melody/v4/application/contract"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodykernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
)

const ServiceForecast = "shop.weather.forecast"

type Forecast interface {
    Celsius(ctx context.Context, city string) (int, error)
}

type remoteForecast struct{}

func (instance *remoteForecast) Celsius(ctx context.Context, city string) (int, error) {
    return 0, fmt.Errorf("the weather service is not set up")
}

type Module struct{}

func NewModule() *Module {
    return &Module{}
}

func (instance *Module) Name() string {
    return "weather"
}

func (instance *Module) Description() string {
    return "the weather at the shop"
}

func (instance *Module) RegisterServices(registrar melodyapplicationcontract.ServiceRegistrar) {
    registrar.RegisterService(
        ServiceForecast,
        func(resolver melodycontainercontract.Resolver) (Forecast, error) {
            return &remoteForecast{}, nil
        },
        melodycontainer.RegisterOptions{},
    )
}

func (instance *Module) RegisterHttpRoutes(kernelInstance melodykernelcontract.Kernel) {
    kernelInstance.HttpRouter().Handle(
        "/weather/:city",
        showWeather,
        melodyhttpcontract.RouteOptions{Name: "weather", Methods: []string{nethttp.MethodGet}},
    )
}

func showWeather(
    runtimeInstance melodycontainercontract.Runtime,
    writer nethttp.ResponseWriter,
    request melodyhttpcontract.Request,
) (melodyhttpcontract.Response, error) {
    forecast, forecastErr := melodyruntime.FromRuntime[Forecast](runtimeInstance, ServiceForecast)
    if nil != forecastErr {
        return nil, forecastErr
    }

    city, _ := request.Parameter("city")
    celsius, celsiusErr := forecast.Celsius(runtimeInstance.Context(), city)
    if nil != celsiusErr {
        return nil, melodyexception.MarkInfrastructureFailure(celsiusErr)
    }

    return melodyhttp.JsonResponse(nethttp.StatusOK, map[string]any{"city": city, "celsius": celsius})
}
```

`MarkInfrastructureFailure` says that something the application depends on did not answer. The client receives `503` and may try again, instead of `500`.

Replace `main.go`:

```go
package main

import (
    "context"
    nethttp "net/http"

    "example.com/shop/weather"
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

    app.RegisterModule(weather.NewModule())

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

## Replace it in a test

`Boot` starts the application and returns its kernel. Replace the service there, before the first request.

Create `weather_test.go`:

```go
package main

import (
    "context"
    "errors"
    nethttp "net/http"
    "strings"
    "testing"

    "example.com/shop/weather"
    "github.com/precision-soft/melody/v4/application"
    "github.com/precision-soft/melody/v4/config"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
)

type fakeForecast struct {
    celsius int
    err     error
}

func (instance *fakeForecast) Celsius(ctx context.Context, city string) (int, error) {
    return instance.celsius, instance.err
}

func newWeatherHandler(t *testing.T, forecast weather.Forecast) nethttp.Handler {
    t.Helper()
    useTestSettings(t)

    app := newApplication(
        context.Background(),
        application.ApplicationConfig{
            RuntimeFlags: application.NewRuntimeFlags(application.RuntimeFlagsConfig{Mode: config.ModeHttp}),
        },
    )
    t.Cleanup(func() {
        if closeErr := app.CloseWithContext(context.Background()); nil != closeErr {
            t.Error(closeErr)
        }
    })

    app.Boot().ServiceContainer().MustOverrideInstance(weather.ServiceForecast, forecast, melodycontainercontract.OverrideOptions{})

    handler, handlerErr := app.HttpHandler()
    if nil != handlerErr {
        t.Fatal(handlerErr)
    }

    return handler
}

func TestWeather(t *testing.T) {
    for _, step := range []struct {
        name     string
        forecast *fakeForecast
        status   int
        contains string
    }{
        {"answers the forecast", &fakeForecast{celsius: 21}, nethttp.StatusOK, `"celsius":21`},
        {"says when the service is down", &fakeForecast{err: errors.New("secret detail")}, nethttp.StatusServiceUnavailable, "error"},
    } {
        t.Run(step.name, func(t *testing.T) {
            answer := send(newWeatherHandler(t, step.forecast), nethttp.MethodGet, "/weather/cluj", "")

            if step.status != answer.Code || false == strings.Contains(answer.Body.String(), step.contains) {
                t.Fatalf("expected status %d with %q, got %d: %s", step.status, step.contains, answer.Code, answer.Body.String())
            }
        })
    }
}
```

## Run the tests

```bash
go test ./...
go test -race ./...
```

`-race` also finds two requests that change the same value at the same time. Run it in CI.

The test application runs with `MELODY_ENV=dev`, so an error answer may contain the detail of the error. In production the client sees only the status text.

## Next

[CONTAINER.md](../package/CONTAINER.md) says what can be replaced and when. [CLOCK.md](../package/CLOCK.md) has a clock a test can set.
