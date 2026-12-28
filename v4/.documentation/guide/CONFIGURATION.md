# Configuration

Give the application its own settings, read them in a handler, and see where each value came from.

Start from the application of [Installation and first application](INSTALLATION.md).

## Where settings come from

Melody reads settings from `.env` files, and only from there: an environment variable of the process is not read. The files are read in this order, and a later one wins:

1. `.env`: the values shared by everyone, in version control.
2. `.env.local`: this machine only, not in version control.
3. `.env.dev` or `.env.prod`: chosen by `MELODY_ENV`.
4. `.env.dev.local` or `.env.prod.local`: this machine, for that environment.

Put passwords in a `.local` file and list `.env*.local` in `.gitignore`.

## Declare a setting

A setting has two names: the key in the `.env` file and the parameter your code reads. Declare both once, with a default and a rule.

Create `shop/settings.go`:

```go
package shop

import (
    melodyconfig "github.com/precision-soft/melody/v4/config"
    melodyconfigcontract "github.com/precision-soft/melody/v4/config/contract"
)

const (
    ParameterCurrency   = "shop.currency"
    ParameterPaymentKey = "shop.payment.key"
)

func EnvironmentKeys() []melodyconfigcontract.EnvironmentKey {
    return []melodyconfigcontract.EnvironmentKey{
        {
            Key:       "APP_CURRENCY",
            Parameter: ParameterCurrency,
            Field:     "shop.EnvironmentKeys APP_CURRENCY",
            Default:   "EUR",
            Rule:      melodyconfig.ChoiceKeyRule([]string{"EUR", "RON", "USD"}),
        },
        {
            Key:       "APP_PAYMENT_KEY",
            Parameter: ParameterPaymentKey,
            Field:     "shop.EnvironmentKeys APP_PAYMENT_KEY",
            Secret:    true,
        },
    }
}
```

- `Default` is used when no file sets the key.
- `Rule` is checked at start. A wrong value stops the application there, not at the first request.
- `Secret` keeps the value out of the debug output.

## Read it

Create `shop/module.go`:

```go
package shop

import (
    nethttp "net/http"

    melodyconfig "github.com/precision-soft/melody/v4/config"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodykernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
)

type Module struct{}

func NewModule() *Module {
    return &Module{}
}

func (instance *Module) Name() string {
    return "shop"
}

func (instance *Module) Description() string {
    return "the settings of the shop"
}

func (instance *Module) RegisterHttpRoutes(kernelInstance melodykernelcontract.Kernel) {
    kernelInstance.HttpRouter().Handle(
        "/settings",
        showSettings,
        melodyhttpcontract.RouteOptions{Name: "settings", Methods: []string{nethttp.MethodGet}},
    )
}

func showSettings(
    runtimeInstance melodycontainercontract.Runtime,
    writer nethttp.ResponseWriter,
    request melodyhttpcontract.Request,
) (melodyhttpcontract.Response, error) {
    configuration := melodyconfig.ConfigMustFromRuntime(runtimeInstance)

    return melodyhttp.JsonResponse(
        nethttp.StatusOK,
        map[string]any{
            "currency":       configuration.MustGet(ParameterCurrency).MustString(),
            "paymentEnabled": "" != configuration.MustGet(ParameterPaymentKey).MustString(),
        },
    )
}
```

Replace `main.go`:

```go
package main

import (
    "context"
    nethttp "net/http"

    "example.com/shop/shop"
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
    applicationConfig.EnvironmentKeys = shop.EnvironmentKeys()
    app := application.NewApplication(ctx, applicationConfig)

    app.RegisterModule(shop.NewModule())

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
echo 'APP_CURRENCY=RON' >> .env.local
go run .
```

In a second terminal:

```bash
curl http://localhost:8080/settings
```

```json
{"currency":"RON","paymentEnabled":false}
```

`debug:parameters` shows every parameter, its key and its value, and hides the secrets:

```bash
go run . debug:parameters
```

Now write a value the rule refuses, `APP_CURRENCY=lei`, in `.env.local` and start again. The application stops with an error. The file `var/log/dev.log` names the key and the values it admits; from rc.2 on, the error in the terminal names the key too.

## Test it

`newTestHandler` writes its own `.env`, so the test does not read the `.env.local` you changed above.

Create `settings_test.go`:

```go
package main

import (
    nethttp "net/http"
    "strings"
    "testing"
)

func TestSettings_UseTheDefaultWhenNoFileSetsTheKey(t *testing.T) {
    answer := send(newTestHandler(t), nethttp.MethodGet, "/settings", "")

    if nethttp.StatusOK != answer.Code || false == strings.Contains(answer.Body.String(), "EUR") {
        t.Fatalf("expected the default currency, got %d: %s", answer.Code, answer.Body.String())
    }
}
```

## Next

[CONFIG.md](../package/CONFIG.md) lists every key of the framework, and how a value refers to another one.
