# Migrate from v3 to v4

Move a v3 application to v4: change the import paths, fix what the compiler names, then check the few changes the compiler cannot see.

This guide covers what almost every application meets. [UPGRADE.md](../UPGRADE.md) lists every change with its symptom and its remedy; search it for the text of an error or for the v3 name that no longer compiles.

Before you start:

- Be on the newest v3 release, with its tests passing.
- Have Go 1.26 or later, and `perl` for the first step.
- Save the output of `go run . --help` and of `go run . debug:router`. Step 6 compares with them.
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
go get github.com/precision-soft/melody/v4@v4.0.0-rc.2
go mod tidy
```

Take each integration you use at its newest `v4` version, for example `go get github.com/precision-soft/melody/integrations/cron/v4@v4.0.0-rc.2`.

`runtime` is now part of `container`. A file that imported both `runtime/contract` and `container/contract` has the same path twice: keep one. Under one name the compiler refuses it; under two aliases it compiles.

Then search your `Makefile`, `Dockerfile` and CI files for `melody/v3`. A build that sets the version with `-ldflags "-X github.com/precision-soft/melody/v3/version.buildVersion=…"` still succeeds, and no longer sets it.

## 2. Fix what the compiler names

```bash
go build -gcflags=-e ./...
```

`-gcflags=-e` prints every error of a package, not only the first ten. A package that imports a broken one is not checked yet, so new errors appear as you fix the first ones. Start with the packages that import nothing of yours, and leave the one that configures the integrations and `main.go` for last: it has the most.

These are the changes most applications meet.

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
+	melodycontainercontract.RegisterOptions{},
 )
```

The options you passed as functions are fields of the same struct: `WithoutTypeRegistration()` is `TypeRegistrationDisabled: true`, `WithTypeRegistration(false)` is `TypeRegistrationRelaxed: true`, and `WithTeardownDependency(name)` is `TeardownDependencyNames: []string{name}`.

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

**Some names of the http package changed.**

| v3                                              | v4                                                                          |
|-------------------------------------------------|-----------------------------------------------------------------------------|
| `router.HandleWithOptions(pattern, handler, …)` | `router.Handle(pattern, handler, …)`                                        |
| `melodyhttp.NewRouteOptions(…)`                 | `melodyhttpcontract.RouteOptions{…}`                                        |
| `router.Group("/admin")`, then `WithNamePrefix` | `router.Group(melodyhttp.GroupConfig{PathPrefix: "/admin", NamePrefix: …})` |
| `request.RuntimeInstance()`                     | `request.Runtime()`                                                         |
| `request.Params()`                              | `request.Parameters()`                                                      |
| `melodyhttp.RedirectResponse(location, status)` | `melodyhttp.RedirectResponse(status, location)`                             |
| `HttpKernel().SetNotFoundHandler(…)`            | the field `HttpKernel.NotFoundHandler` of `ApplicationConfig`               |

**A path parameter is read with `Parameter`.**

```diff
-id, _ := request.Param("id")
+id, _ := request.Parameter("id")
```

**Pass the runtime down, not its context.** The cache, the audit trail, the outbox, the storages and the locks take `runtimeInstance` where they took `ctx` or nothing. Change your own services and repositories to take it too, from the handler down. This is the largest part of the work.

```diff
-func (instance *Products) Rename(ctx context.Context, id string, name string) error {
+func (instance *Products) Rename(runtimeInstance melodycontainercontract.Runtime, id string, name string) error {
```

Where a layer puts something in the context, a transaction or a value, pass `runtime.WithContext(runtimeInstance, ctx)`: the plain runtime would lose it.

**The cache reads into a target.**

```diff
-value, exists, err := cacheInstance.Get("product.1")
+var product Product
+exists, err := cacheInstance.Get(runtimeInstance, "product.1", &product)
```

A lifetime is `bound.Of(5 * time.Minute)`. `0`, which meant "never expires", is `bound.UnlimitedDuration()`. `Set` takes its options last: `cacheInstance.Set(runtimeInstance, key, value, bound.Of(5 * time.Minute), melodycachecontract.SetOptions{})`. In a handler, `cache.MustFromRuntime(runtimeInstance)` returns a cache that already holds the runtime.

**Resolving a service takes the context first.**

```diff
-mailer := container.MustFromResolver[*Mailer](resolver, ServiceMailer)
+mailer := container.MustFromResolver[*Mailer](resolver.Runtime().Context(), resolver, ServiceMailer)
```

The same holds for every function that ends in `FromResolver`, such as `config.ConfigMustFromResolver`. Use `resolver.Runtime().Context()` only inside a provider. A helper that a handler calls takes the runtime instead, otherwise it no longer stops when the request is cancelled.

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

The cache one is named `cache.MustFromRuntime`.

**A parameter is read as text with `MustString`, or with `Text`, which returns an error.** `String()` is gone.

```diff
-currency := configuration.MustGet("shop.currency").String()
+currency := configuration.MustGet("shop.currency").MustString()
```

On a value that is not text, `MustString` panics where `String` answered an empty text. Read those with `Int`, `Bool` or `Duration`.

**A service closes with a context.** A registered type that has only `Close() error` is refused when the application starts, or at its first use when the provider returns an interface. Rename the method on your own type:

```diff
-func (instance *Mailer) Close() error {
+func (instance *Mailer) CloseWithContext(closeContext context.Context) error {
```

`CloseWithContext` gets a context, not a runtime, and at that point nothing new can be resolved. If the close needs another service, resolve it in the provider and keep it in a field.

For a type you do not own, such as `*sql.DB`, give the registration a closer:

```diff
-	melodycontainercontract.RegisterOptions{},
+	melodycontainercontract.RegisterOptions{
+		Closer: melodycontainer.NewCloser(func(closeContext context.Context, database *sql.DB) error {
+			return database.Close()
+		}),
+	},
```

A `*bun.DB` is refused the same way. When it comes from a manager registry, the registry closes it: give it a closer that does nothing.

**A logger is given at construction.** `SetLogger` is gone from the event hub and from the manager registry of bunorm: the logger is a field of their configuration. Build them in a service provider, where your logger resolves. If the field is empty, their failures go to the standard error stream and not to your log, and nothing tells you.

**Middleware priorities are reversed.** The higher priority now runs first. Negate every number you had; nothing warns you about one you missed:

```diff
-registrar.UseWithPriority(-500, NewTimingMiddleware())
+registrar.Use(melodyapplicationcontract.MiddlewareRegistration{Priority: 500, Middlewares: []melodyhttpcontract.Middleware{NewTimingMiddleware()}})
```

The priorities of event listeners did not change. They moved into a struct: `NewSubscribedEvent(listener, 10)` is `NewSubscribedEvent(listener, melodyeventcontract.ListenerConfig{Priority: 10})`. In the same way, `LogContext(err, context)` is `LogContext(err, exception.LogContextOptions{Extra: context})`.

**The message id comes first in a translation catalog.** All three arguments are texts, so the old order compiles and shows every message as its id:

```diff
-catalog.Add("messages", "product.created", "The product was created")
+catalog.Add("product.created", "messages", "The product was created")
```

**`Trans` is `Translate`, and it returns an error too.** For a missing message it still returns the id, with `translation.ErrMessageNotFound`. Ignore that one error, unless a missing text should fail the request.

**The integrations follow the same rule.** What a call needs comes first and the options come last, in one struct.

| v3                                                         | v4                                                                                                                  |
|------------------------------------------------------------|---------------------------------------------------------------------------------------------------------------------|
| `mysql.NewProvider(mysql.WithInsecure(true))`              | `mysql.NewProvider(mysql.ProviderConfig{Insecure: true})`                                                           |
| `rueidis.NewLocker(client)`                                | `rueidis.NewLocker(connection, rueidis.LockerConfig{})`, over the `*rueidis.Connection` that `Open` returns         |
| `cron.ModuleConfig{RunnerCommands: list}`                  | `cron.ModuleConfig{Runner: cron.RunnerConfig{Commands: list}}`                                                      |
| `outbox.ModuleConfig{StoreFactory: …, RelayFactory: …}`    | `outbox.ModuleConfig{Store: …, Relay: …}`                                                                           |
| `messagebus.NewManager(name, first, second)`               | `messagebus.NewManager(name, []melodymessagebuscontract.Middleware{first, second}, messagebus.ManagerConfig{})`     |
| `awss3.NewClient(awss3.Config{Endpoint: e, Secure: true})` | `awss3.NewClient(e, awss3.Config{AccessKey: a, SecretKey: k})`: `Secure` is now `Insecure`, with the opposite value |
| `UseCipher(cipher)` of the encrypt module                  | nothing: the encrypt module installs its cipher                                                                     |

Opening a connection now takes a runtime, which does not exist before the application is built. Open it in the module's own function, such as `Connection` of the rueidis module.

**`main.go` changes in every application.**

```diff
-melodyclioutput.SetApplicationVersion(applicationVersion)
-app := application.NewApplication(ctx, embeddedEnvFiles, embeddedPublicFiles)
+app := application.NewApplication(ctx, application.ApplicationConfig{
+	Version:          applicationVersion,
+	EnvironmentFiles: embeddedEnvFiles,
+	PublicFiles:      embeddedPublicFiles,
+})
```

`app.Close()` is `app.CloseWithContext(ctx)`, and `LogOnRecoverAndExit` takes `melodylogging.ExitOptions{}` last. Delete any call that armed the parallel teardown: it is the default now, and behind a type assertion the old call compiles and does nothing.

**Security takes two structs.** `SetGlobal(GlobalConfig{…})` holds what every firewall shares and `AddFirewall(name, matcher, source, FirewallConfig{…})` the rest; the [security guide](SECURITY.md) shows a whole `RegisterSecurity`. The application refuses to start when no access rule covers `/`, and when a login has no `Limiter`. A firewall with rules of its own needs one that covers its whole prefix: match it with `NewSegmentPrefixMatcher("/internal")`, not `NewPathPrefixMatcher("/internal")`, when its rule is a segment rule on `/internal`.

A firewall that was stateless keeps that in its token source: `AuthenticatorTokenSourceConfig{Stateless: true}` for an API key. Without it, a write that also carries a session cookie or comes from another origin is refused.

The `Login` and `Logout` doors of a firewall answer before the middlewares run. If a middleware protected your login route, for example by refusing blocked clients, move that check to a `kernel.request` listener, or keep your own route.

Short secrets are refused. An API key needs 32 bytes, counting a `Bearer ` in front of it; `MinimumKeyLength` lowers that. A TOTP secret needs 16 bytes, checked when a code is, so a user enrolled with a shorter one can no longer sign in; `MinimumSecretBytes` lowers that. `TotpSecondFactorAuthenticatorConfig` needs a `Name`: use the firewall's.

**Generated wiring is generated again.** The v3 file does not compile, and the command that writes it is part of the application that imports it. Fix the bind set first, then generate from a small program that imports only the bind set, as [the example does](../../.example/wiring/generate/main.go).

**Compile the tests too.** `go build` skips them:

```bash
go test -gcflags=-e -run '^$' ./...
```

This lists every error and runs no test; `go vet` stops at the first error of a package. They can hold more errors than the code. The most common one is a test double that no longer satisfies an interface: embed the interface in it and write only the methods the test calls. A cache double also needs `RoundTrip`, which `Remember` calls.

The other common ones:

| v3                                                           | v4                                                                    |
|--------------------------------------------------------------|-----------------------------------------------------------------------|
| `runtime.New(ctx, scope, container)`                         | `runtime.NewRequest(ctx, scope)`, or `runtime.NewRun` for a command   |
| `container.NewContainer()`                                   | `container.NewContainer(container.ContainerConfig{})`                 |
| `http.NewRequest(request, parameters, runtime, context)`     | `http.NewRequest(request, runtime, http.RequestConfig{…})`            |
| `request.Attributes().Set(RequestAttributeSession, session)` | `http.SetRequestSession(request, session)`                            |
| `event.NewEvent(name, payload, clock)`                       | the last argument is a `time.Time`                                    |
| `EnvKey`, `EnvProduction` of the `config` package            | `config.EnvironmentNameKey`, `config.EnvironmentProduction`           |
| `event.NewEventDispatcher(clock)`                            | `event.NewEventDispatcher(event.EventDispatcherConfig{Clock: clock})` |
| `NewManagerOwningBackend` (cache)                            | `cache.NewManager`, with `OwnsBackend: true` in `cache.ManagerConfig` |
| `UseCipher(cipher)` in a test                                | `encrypttest.Install(t, encrypt.ModuleConfig{…})`                     |
| an instant answered by a revocation store                    | a `RevocationGeneration`: compare the one before with the one after   |

Use a new scope for each runtime: one scope cannot serve both a request and a command.

Three mistakes compile and fail only when the test runs:

- A test that builds a production configuration needs a `MELODY_SECRET` of 32 characters.
- `runtimeInstance.Scope()` is not a registrar: the type assertion compiles and panics. A test that registers through the runtime's container keeps the container in a variable.
- An S3 double that answers 404 to every `HEAD` now says that the bucket is missing. Let it answer 200 for the bucket.

Run the tests after step 4: until then, a test that starts the application fails. [How to upgrade](../UPGRADE.md#how-to-upgrade-from-the-third-major) ends with what a test needs in v4.

## 3. Fix the module hooks

Do this step even if everything compiles. A module's hooks are found by their signature, and `RegisterCliCommands` has a new one:

```diff
-func (instance *Module) RegisterCliCommands(kernelInstance melodykernelcontract.Kernel) []melodyclicontract.Command {
-	return []melodyclicontract.Command{&listCommand{}}
+func (instance *Module) RegisterCliCommands(kernelInstance melodykernelcontract.Kernel, registrar melodyapplicationcontract.CliCommandRegistrar) {
+	registrar.AddCliCommand(melodyapplicationcontract.CliCommandRegistration{Command: &listCommand{}})
 }
```

`RegisterHttpHandlerDecorators` changed the same way. On `v4.0.0-rc.1` a module that keeps the old form compiles, starts, and silently has no commands. From `v4.0.0-rc.2` on, the application refuses to start and names the method.

One line per hook lets the compiler tell you:

```diff
+var _ melodyapplicationcontract.CliModule = (*Module)(nil)
```

A validation constraint of your own that takes parameters has the same trap: `WithParams` is now [`WithParameters`](../UPGRADE.md#validation-withparams-is-withparameters). With the old name it compiles, but a rule that hands it parameters refuses every value, and one without them runs with none. The same kind of line protects it:

```diff
+var _ melodyvalidationcontract.ParameterizedConstraint = (*MyConstraint)(nil)
```

## 4. Declare your own `.env` keys

Before the first start, read the list in step 4 of [How to upgrade from the third major](../UPGRADE.md#how-to-upgrade-from-the-third-major): it holds the changes that compile and behave differently.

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

If a module already registers the parameter with `RegisterParameter("shop.currency", "%APP_CURRENCY%")`, delete that line. Both together are refused. To keep it instead, do not declare the key and write `%env(APP_CURRENCY)%`.

If you miss one, `Get` answers nil and `MustGet` panics when it is called. From `v4.0.0-rc.2` on, `Get` also writes a warning. Look on the standard error of the process, not in the file at `MELODY_LOG_PATH`, for `asked for by the name of an environment key`: it says which key to declare, or which parameter to read when the key is declared already.

The cron module declares its own keys. Delete your `melody.cron.*` registrations and rename their lines in `.env` as [this table](../UPGRADE.md#cron-the-module-reads-melody_cron_) says. An entry that sets `User` is refused when `melody:cron:run` runs it too: set `EntryUserIgnored: true` in `RunnerConfig` to run it there as the user of the process.

To find every place, search the code and the `.env` files for:

- `Get(` and `MustGet(` with an upper-case name;
- `%APP_…%`, which is now `%env(APP_…)%`;
- `%env(default:`, which is now the `Default` of the declared key;
- `MarkParameterSecret(` with a key's name, which is now `Secret: true` on the declared key.

These names of the framework changed. The application refuses to start on an old one:

| v3                                 | v4                                                     |
|------------------------------------|--------------------------------------------------------|
| `MELODY_PUBLIC_DIR`                | `MELODY_PUBLIC_DIRECTORY`                              |
| `MELODY_STATIC_ENABLE_CACHE=false` | `MELODY_STATIC_CACHE_DISABLED=true`: the value inverts |
| `%kernel.project_dir%`             | `%kernel.project_directory%`                           |
| `%kernel.logs_dir%`                | `%kernel.logs_directory%`                              |
| `%kernel.cache_dir%`               | `%kernel.cache_directory%`                             |
| `%kernel.public_dir%`              | `%kernel.public_directory%`                            |

When a refusal on the terminal does not say which setting it means, look at the last record in the file at `MELODY_LOG_PATH`: its `context` has the names.

In Go code nothing is refused: `Get("kernel.project_dir")` answers nil. Search for `"kernel.` too, or use the constants of the [`config`](../../config/environment.go) package.

`MELODY_ENV` is now required, in `.env` or `.env.local`. One key is new and required: outside `dev`, the application refuses to start without `MELODY_SECRET`, at least 32 random bytes, the same on every replica. [Deployment](DEPLOYMENT.md) shows how to make one.

Sessions now end 24 hours after the last write; in v3 they never did. `MELODY_HTTP_SESSION_TTL` changes that. A `0` is refused: write `unlimited` for sessions that never end. An account keeps ten sessions, and the next sign-in ends its oldest one; `MELODY_HTTP_SESSION_MAX_PER_ACCOUNT` changes that.

## 5. Tell the clients of your API

The JSON body of an error changed. In v3 `error` was a text; in v4 it is an object:

```json
{"error":"no product has this id","requestId":"b08baea8-a848-44fe-a440-979927590088","time":"2027-01-10T09:30:00Z"}
```

```json
{"error":{"message":"no product has this id"},"requestId":"ed7b88b5-3d1f-4cd8-825c-7797df0debb4","status":404,"time":"2027-01-10T09:30:00Z"}
```

A browser script or a mobile application that shows `body.error` must read `body.error.message`. The fields that failed validation stay in `validationErrors`.

Two kinds of request that v3 accepted are refused:

- **JSON without its content type.** A JSON body must carry `Content-Type: application/json`, otherwise the answer is 415. `HttpKernel.JsonMediaTypeUnchecked` in `ApplicationConfig` accepts the old requests while the clients change.
- **A write that does not say where it comes from.** A browser states its origin by itself. A script or a server that sends the session cookie of a signed-in user must send `Origin` or `X-CSRF-Token`, otherwise the answer is 403. If your pages are served from another origin, list it in `Csrf.TrustedOrigins` of `GlobalConfig`. The details are in [UPGRADE.md](../UPGRADE.md#security-an-unsafe-request-that-rides-a-session-is-checked-for-forgery).

## 6. Check before the first deploy

- Run `go test ./...`.
- Run `go run . --help` and compare the list of commands with the v3 one.
- Run `go run . debug:router` and compare the routes the same way.
- Run `go run . debug:parameters` and check that your own settings have the values you expect. They are listed under their new names.
- Mail: a server without STARTTLS is refused unless you allow it.
- Object storage: the S3 client uses https unless its configuration sets `Insecure`.
- MySQL, when the v3 processes did not run in UTC: v4 reads every `DATETIME` they wrote from a local time shifted by the offset, in your own tables, the audit tables and the outbox. Stop v3, [correct each column once](../UPGRADE.md#bunorm-mysql-every-time-is-written-in-utc), then start v4. Do not run both on these tables: afterwards nothing tells the old rows from the new ones.
- Amqp: a queue that v3 declared without `DeadLetter: true` is refused with `PRECONDITION_FAILED`, because v4 adds a dead-letter queue by default. Set `DeadLetterDisabled: true` in its `TransportConfig` to keep it as it is.
- Outbox: run [the statements for your database](../UPGRADE.md#outbox-the-third-majors-table-altered-in-one-pass) before the deploy, and the one that sets `sent_at` again after the last v3 relay stops. The rows v3 left waiting name no transport: keep one v4 relay without a `TransportName` until they are sent, since a relay that names one never takes them.
- Cron: stop every v3 runner before the first v4 runner starts. v3 takes no lock per run, so beside it the same job runs twice.
- Audit: the first start builds two indexes on the audit tables, and on PostgreSQL audited writes wait meanwhile. For a large table, [build them in a migration](../UPGRADE.md#bunorm-audit-the-trail-is-indexed-and-a-file-line-drops-the-constant-id).
- Redis: opaque tokens issued by v3 are refused, so their owners sign in again.
- JSON web tokens: when the validator has a revocation store, those issued by v3 are refused too, so issue new ones. Without that store they keep working.
- Metrics: the request metrics have new names, so dashboards and alerts need them.

If v3 and v4 run side by side during the deploy, keep each client on one of them: they do not share sessions or opaque tokens.

## 7. Know the way back to v3

Before the deploy, copy the file that holds the sessions, if you keep them in one, and back up the database. To go back:

1. Stop the v4 processes that write to the outbox, let the v4 relay send what is waiting, then stop every v4 process. The v3 relay ignores the transport and the headers a row names, and sends it to its own transport.
2. Delete the session file: v3 cannot read a file that v4 has opened, and everyone signs in again. The copy keeps them signed in, but it also brings back every session that ended while v4 ran, by a sign-out or because you ended it. Use it only if that is acceptable.
3. On MySQL, if you moved times to UTC, move them back with the two zones exchanged, the rows v4 wrote included.
4. Start v3, but send it no traffic yet. The new columns of the outbox can stay.
5. Revoke, on v3, the tokens of every user whose access you ended while v4 ran, the opaque ones and the JSON web tokens. v3 knows nothing of what v4 revoked, and accepts them again until they expire. Then open the traffic.

Two things do not come back. Browsers that visited the site over https keep it on https for up to a year. Values that v4 encrypted under [`SealBindings`](../../../integrations/bunorm/v4/encrypt/README.md) are not readable by v3, so declare none until you are sure you stay.

The steps that need more detail are in [How to upgrade from the third major](../UPGRADE.md#how-to-upgrade-from-the-third-major).
