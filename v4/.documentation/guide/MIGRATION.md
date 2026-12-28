# Migrate from v3 to v4

Move a v3 application to v4: change the import paths, fix what the compiler names, then check the few changes the compiler cannot see.

This guide covers what almost every application meets. [UPGRADE.md](../UPGRADE.md) lists every change with its symptom and its remedy; search it for the text of an error.

Before you start:

- Be on the newest v3 release, with its tests passing.
- Have Go 1.26 or later, and `perl` for the first step.
- Work on a branch. v4 is a release candidate, so keep production on v3 until `v4.0.0`.

## 1. Change the import paths

The core and the integrations move together, in one step. Run this in the root of your application:

```bash
find . -name '*.go' -exec perl -pi -e '
    s{melody/v3/runtime/contract}{melody/v4/container/contract};
    s{melody/v3/runtime"}{melody/v4/container/runtime"};
    s{(precision-soft/melody)/v3}{$1/v4};
    s{(melody/integrations/)awss3/v3}{$1aws/s3/v4};
    s{(melody/integrations/[^"]*)/v3}{$1/v4};
' {} +
go get github.com/precision-soft/melody/v4@v4.0.0-rc.1
go mod tidy
```

Take each integration you use at the same version, for example `go get github.com/precision-soft/melody/integrations/cron/v4@v4.0.0-rc.1`.

`runtime` is now part of `container`. A file that imported both `runtime/contract` and `container/contract` has the same path twice: keep one.

## 2. Fix what the compiler names

```bash
go build -gcflags=-e ./...
```

`-gcflags=-e` prints every error, not only the first ten. These are the ones most applications see.

**Options are a struct, always passed.** An empty one keeps the defaults.

```diff
-app := application.NewApplication(ctx, nil, nil)
+app := application.NewApplication(ctx, application.ApplicationConfig{})
```

```diff
 registrar.RegisterService(
     ServiceRepository,
     func(resolver melodycontainercontract.Resolver) (*Repository, error) {
         return NewRepository(), nil
     },
+    melodycontainercontract.RegisterOptions{},
 )
```

The embedded files you passed to `NewApplication` are now the fields `EnvironmentFiles` and `PublicFiles` of [`ApplicationConfig`](../../application/application_new.go).

**A route takes its name and methods in its options.**

```diff
-app.RegisterHttpRoute(nethttp.MethodGet, "/health", healthHandler)
+app.RegisterHttpRoute("/health", healthHandler, melodyhttpcontract.RouteOptions{Methods: []string{nethttp.MethodGet}})
```

```diff
-router.HandleNamed("product.list", nethttp.MethodGet, "/products", listProducts)
+router.Handle("/products", listProducts, melodyhttpcontract.RouteOptions{Name: "product.list", Methods: []string{nethttp.MethodGet}})
```

```diff
-router.HandleNamed("product.create", nethttp.MethodPost, "/products", melodyhttp.JsonHandler(createProduct))
+melodyhttp.HandleJson(router, "/products", createProduct, melodyhttpcontract.RouteOptions{Name: "product.create", Methods: []string{nethttp.MethodPost}}, melodyhttp.JsonHandlerConfig{})
```

**A path parameter is read with `Parameter`.**

```diff
-id, _ := request.Param("id")
+id, _ := request.Parameter("id")
```

**Resolving a service takes the context first.**

```diff
-mailer := container.MustFromResolver[*Mailer](resolver, ServiceMailer)
+mailer := container.MustFromResolver[*Mailer](resolver.Runtime().Context(), resolver, ServiceMailer)
```

The same holds for every function that ends in `FromResolver`, such as `config.ConfigMustFromResolver`.

**A handler resolves from the runtime itself.** `Runtime` has no `Container()` any more.

```diff
-mailer := container.MustFromResolver[*Mailer](runtimeInstance.Container(), ServiceMailer)
+mailer := runtime.MustFromRuntime[*Mailer](runtimeInstance, ServiceMailer)
```

The framework's own `…FromContainer` functions are gone for the same reason. In a handler, use the `…FromRuntime` one:

```diff
-configuration := config.ConfigMustFromContainer(runtimeInstance.Container())
+configuration := config.ConfigMustFromRuntime(runtimeInstance)
```

**A parameter is read as text with `MustString`, or with `Text`, which returns an error.** `String()` is gone.

```diff
-currency := configuration.MustGet("shop.currency").String()
+currency := configuration.MustGet("shop.currency").MustString()
```

## 3. Fix the module hooks

Do this step even if everything compiles. A module's hooks are found by their signature, and `RegisterCliCommands` has a new one:

```diff
-func (instance *Module) RegisterCliCommands(kernelInstance melodykernelcontract.Kernel) []melodyclicontract.Command {
-    return []melodyclicontract.Command{&listCommand{}}
+func (instance *Module) RegisterCliCommands(kernelInstance melodykernelcontract.Kernel, registrar melodyapplicationcontract.CliCommandRegistrar) {
+    registrar.AddCliCommand(melodyapplicationcontract.CliCommandRegistration{Command: &listCommand{}})
 }
```

`RegisterHttpHandlerDecorators` changed the same way. On `v4.0.0-rc.1` a module that keeps the old form compiles, starts, and silently has no commands. From `v4.0.0-rc.2` on, the application refuses to start and names the method.

One line per hook lets the compiler tell you:

```diff
+var _ melodyapplicationcontract.CliModule = (*Module)(nil)
```

## 4. Declare your own `.env` keys

In v3 you could read a key from `.env` by its name, as in `configuration.Get("APP_CURRENCY")`. In v4 that answers nil. Declare the key and read its parameter.

Create `settings/environment.go`:

```go
package settings

import (
    melodyconfigcontract "github.com/precision-soft/melody/v4/config/contract"
)

const ParameterCurrency = "shop.currency"

func EnvironmentKeys() []melodyconfigcontract.EnvironmentKey {
    return []melodyconfigcontract.EnvironmentKey{
        {
            Key:       "APP_CURRENCY",
            Parameter: ParameterCurrency,
            Field:     "settings.EnvironmentKeys APP_CURRENCY",
            Default:   "EUR",
        },
    }
}
```

Set `Secret: true` on a password or a token. Then pass the keys to the application and read the parameter:

```diff
-app := application.NewApplication(ctx, application.ApplicationConfig{})
+app := application.NewApplication(ctx, application.ApplicationConfig{EnvironmentKeys: settings.EnvironmentKeys()})
```

```diff
-currency := configuration.Get("APP_CURRENCY")
+currency := configuration.Get(settings.ParameterCurrency)
```

To find every place, search the code for `Get(` and `MustGet(` with an upper-case name.

Three framework keys have a new name. The application refuses to start on an old one and names the new one:

| v3                                         | v4                                                     |
|--------------------------------------------|--------------------------------------------------------|
| `MELODY_PUBLIC_DIR`                        | `MELODY_PUBLIC_DIRECTORY`                              |
| `MELODY_HTTP_SESSION_PERSISTENCE_TIMEOUT`  | `MELODY_HTTP_SESSION_STORAGE_TIMEOUT`                  |
| `MELODY_STATIC_ENABLE_CACHE=false`         | `MELODY_STATIC_CACHE_DISABLED=true`: the value inverts |

## 5. Tell the clients of your API

The JSON body of an error changed. In v3 `error` was a text; in v4 it is an object:

```json
{"error":"no product has this id","requestId":"b08baea8-a848-44fe-a440-979927590088","time":"2027-01-10T09:30:00Z"}
```

```json
{"error":{"message":"no product has this id"},"requestId":"ed7b88b5-3d1f-4cd8-825c-7797df0debb4","status":404,"time":"2027-01-10T09:30:00Z"}
```

A browser script or a mobile application that shows `body.error` must read `body.error.message`. The fields that failed validation stay in `validationErrors`.

## 6. Check before the first deploy

- Run `go run . --help` and compare the list of commands with the v3 one.
- Run `go run . debug:router` and compare the routes the same way.
- Run `go run . debug:parameters` and check that your own settings have the values you expect.
- Mail: a server without STARTTLS is refused unless you allow it.
- Object storage: the S3 client uses https unless its configuration sets `Insecure`.
- Outbox: alter the table [with one statement](../UPGRADE.md#outbox-the-third-majors-table-altered-in-one-pass) before the deploy.
- Redis: tokens issued by v3 are refused, so their owners sign in again.
- Metrics: the request metrics have new names, so dashboards and alerts need them.

If v3 and v4 run side by side during the deploy, keep each client on one of them: they do not share sessions or opaque tokens.

The steps that need more detail are in [How to upgrade from the third major](../UPGRADE.md#how-to-upgrade-from-the-third-major).
