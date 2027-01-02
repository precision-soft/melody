# Cache and sessions

Answer a slow question once, remember what a visitor chose, and share both between the instances of the application with Redis.

Start from the application of [Installation and first application](INSTALLATION.md). A cache keeps a copy of something you can read again, for everybody. A session keeps something about one visitor, who is recognised by a cookie. Both work in memory with no settings.

## Cache something slow

The products stand for a database that needs a moment for every read. Create `catalogue/repository.go`:

```go
package catalogue

import (
	"sync"
	"time"
)

type Product struct {
	Id    string `json:"id"`
	Name  string `json:"name"`
	Price int64  `json:"price"`
}

type Repository struct {
	products sync.Map
}

func NewRepository() *Repository {
	repository := &Repository{}
	repository.Save(Product{Id: "tea", Name: "Green tea", Price: 1250})

	return repository
}

func (instance *Repository) Find(id string) (Product, bool) {
	time.Sleep(300 * time.Millisecond)
	value, found := instance.products.Load(id)
	product, _ := value.(Product)

	return product, found
}

func (instance *Repository) Save(product Product) {
	instance.products.Store(product.Id, product)
}
```

Create `catalogue/module.go`:

```go
package catalogue

import (
	nethttp "net/http"
	"time"

	melodybound "github.com/precision-soft/melody/v4/bound"
	melodycache "github.com/precision-soft/melody/v4/cache"
	melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
	melodyexception "github.com/precision-soft/melody/v4/exception"
	melodyhttp "github.com/precision-soft/melody/v4/http"
	melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
	melodykernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
)

type Module struct {
	repository *Repository
}

func NewModule(repository *Repository) *Module {
	return &Module{repository: repository}
}

func (instance *Module) Name() string {
	return "catalogue"
}

func (instance *Module) Description() string {
	return "the products of the shop"
}

func (instance *Module) RegisterHttpRoutes(kernelInstance melodykernelcontract.Kernel) {
	router := kernelInstance.HttpRouter()
	router.Handle("/products/:id", instance.showProduct, melodyhttpcontract.RouteOptions{Name: "product.show", Methods: []string{nethttp.MethodGet}, Requirements: map[string]string{"id": "[a-z0-9-]{1,64}"}})
	router.Handle("/currency", showCurrency, melodyhttpcontract.RouteOptions{Name: "currency.show", Methods: []string{nethttp.MethodGet}})
	melodyhttp.HandleJson(router, "/products/:id", instance.changePrice, melodyhttpcontract.RouteOptions{Name: "product.change", Methods: []string{nethttp.MethodPut}, Requirements: map[string]string{"id": "[a-z0-9-]{1,64}"}}, melodyhttp.JsonHandlerConfig{})
	melodyhttp.HandleJson(router, "/currency", chooseCurrency, melodyhttpcontract.RouteOptions{Name: "currency.choose", Methods: []string{nethttp.MethodPut}}, melodyhttp.JsonHandlerConfig{})
}

type changePriceBody struct {
	Price int64 `json:"price" validate:"greaterThan=0"`
}

func (instance *Module) showProduct(runtimeInstance melodycontainercontract.Runtime, writer nethttp.ResponseWriter, request melodyhttpcontract.Request) (melodyhttpcontract.Response, error) {
	id, _ := request.Parameter("id")

	product, findErr := melodycache.Remember(
		melodycache.MustFromRuntime(runtimeInstance),
		"product:"+id,
		melodycache.RememberOptions{Ttl: melodybound.Of(10 * time.Minute)},
		func(flightRuntime melodycontainercontract.Runtime, item *melodycache.RememberItem) (Product, error) {
			product, found := instance.repository.Find(id)
			if false == found {
				return Product{}, melodyexception.NotFound("no product has this id")
			}

			return product, nil
		},
	)
	if nil != findErr {
		return nil, findErr
	}

	return melodyhttp.JsonResponse(nethttp.StatusOK, product)
}

func (instance *Module) changePrice(runtimeInstance melodycontainercontract.Runtime, request melodyhttpcontract.Request, body changePriceBody) (melodyhttpcontract.Response, error) {
	id, _ := request.Parameter("id")

	product, found := instance.repository.Find(id)
	if false == found {
		return nil, melodyexception.NotFound("no product has this id")
	}

	product.Price = body.Price
	instance.repository.Save(product)

	if deleteErr := melodycache.MustFromRuntime(runtimeInstance).Delete("product:" + id); nil != deleteErr {
		return nil, deleteErr
	}

	return melodyhttp.JsonResponse(nethttp.StatusOK, product)
}
```

- [`Remember`](../../cache/remember.go) returns the copy when there is one. Otherwise it runs the function and keeps the result for 10 minutes. When many requests ask for the same key at once, an instance runs the function one time and all of them get its result. An error is not kept. A key has no spaces, so `Requirements` admits only simple ids.
- After a change, delete the key. A read that began before the change can still put the old value back, so choose a lifetime you can live with.

## Remember what a visitor chose

Create `catalogue/currency.go`:

```go
package catalogue

import (
	nethttp "net/http"

	melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
	melodyhttp "github.com/precision-soft/melody/v4/http"
	melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
)

const sessionKeyCurrency = "catalogue.currency"

type currencyBody struct {
	Currency string `json:"currency" validate:"regex=^(EUR|RON|USD)$,notBlank"`
}

func chooseCurrency(runtimeInstance melodycontainercontract.Runtime, request melodyhttpcontract.Request, body currencyBody) (melodyhttpcontract.Response, error) {
	session, sessionErr := melodyhttp.RequestSession(request)
	if nil != sessionErr {
		return nil, sessionErr
	}

	session.Set(sessionKeyCurrency, body.Currency)

	return melodyhttp.JsonResponse(nethttp.StatusOK, body)
}

func showCurrency(runtimeInstance melodycontainercontract.Runtime, writer nethttp.ResponseWriter, request melodyhttpcontract.Request) (melodyhttpcontract.Response, error) {
	session, sessionErr := melodyhttp.RequestSession(request)
	if nil != sessionErr {
		return nil, sessionErr
	}

	response, responseErr := melodyhttp.JsonResponse(nethttp.StatusOK, currencyBody{Currency: session.String(sessionKeyCurrency)})
	if nil != responseErr {
		return nil, responseErr
	}
	response.Headers().Set("Cache-Control", "no-store")

	return response, nil
}
```

- A session starts at the first `Set`. Melody saves it after the handler and sends the cookie. A visitor for whom nothing is kept gets no cookie.
- `no-store` keeps an answer that belongs to one visitor out of every cache on the way. Melody adds `private` only to the answer that sends the cookie.
- A session lives 24 hours after its last change; `MELODY_HTTP_SESSION_TTL` sets another time. To keep who is signed in, follow [Sign in and permissions](SECURITY.md). It also gives the session a new id at sign-in.

The module is registered right after `application.NewApplication`. Replace `main.go`:

```go
package main

import (
	"context"
	nethttp "net/http"

	"example.com/shop/catalogue"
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

	app.RegisterModule(catalogue.NewModule(catalogue.NewRepository()))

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

Run `go run .`. In a second terminal, `-w` prints how long the answer takes:

```bash
curl -w '  %{time_total}s\n' http://localhost:8080/products/tea
curl -w '  %{time_total}s\n' http://localhost:8080/products/tea
curl -w '\n' -X PUT -H 'Content-Type: application/json' -d '{"price":1400}' http://localhost:8080/products/tea
curl -w '  %{time_total}s\n' http://localhost:8080/products/tea
```

```text
{"id":"tea","name":"Green tea","price":1250}  0.302734s
{"id":"tea","name":"Green tea","price":1250}  0.000754s
{"id":"tea","name":"Green tea","price":1400}
{"id":"tea","name":"Green tea","price":1400}  0.301297s
```

`-c` saves the cookie and `-b` sends it back:

```bash
curl -c cookies.txt -X PUT -H 'Content-Type: application/json' -d '{"currency":"RON"}' http://localhost:8080/currency
curl -b cookies.txt http://localhost:8080/currency
curl http://localhost:8080/currency
```

The first two answer `{"currency":"RON"}`. The last one sends no cookie and gets `{"currency":""}`. Restart the application and send the cookie once more: the currency is empty. The session lived in the memory of the process. A second instance would not know it either, and would keep a cache of its own.

## Share both with Redis

```bash
docker run -d --name shop-redis -p 127.0.0.1:6379:6379 redis:7
go get github.com/precision-soft/melody/integrations/rueidis/v4@v4.0.0-rc.2
```

Create `shared/module.go`:

```go
package shared

import (
	melodyrueidis "github.com/precision-soft/melody/integrations/rueidis/v4"
	melodyrueidiscache "github.com/precision-soft/melody/integrations/rueidis/v4/cache"
	melodyapplicationcontract "github.com/precision-soft/melody/v4/application/contract"
	melodyconfigcontract "github.com/precision-soft/melody/v4/config/contract"
	melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
)

func EnvironmentKeys() []melodyconfigcontract.EnvironmentKey {
	return []melodyconfigcontract.EnvironmentKey{
		{Key: "APP_REDIS_ADDRESS", Parameter: "shop.redis.address", Field: "shared.APP_REDIS_ADDRESS"},
		{Key: "APP_REDIS_PASSWORD", Parameter: "shop.redis.password", Field: "shared.APP_REDIS_PASSWORD", Secret: true},
	}
}

func Modules(configuration melodyconfigcontract.Configuration) []melodyapplicationcontract.Module {
	address := configuration.MustGet("shop.redis.address").MustString()
	if "" == address {
		return nil
	}

	password := configuration.MustGet("shop.redis.password").MustString()
	provider := melodyrueidis.NewProvider(configuration.Kernel().Namespace(), melodyrueidis.ProviderConfig{})

	return []melodyapplicationcontract.Module{
		melodyrueidis.NewModule(melodyrueidis.ModuleConfig{
			Connection: func(resolver melodycontainercontract.Resolver) (*melodyrueidis.Connection, error) {
				return provider.Open(resolver.Runtime(), melodyrueidis.ConnectionParameters{Address: address, Password: password})
			},
			ConnectionBuiltAtBoot: true,
			ConnectionBootFailure: melodycontainercontract.BootFailureFailsBoot,
			Session:               &melodyrueidis.SessionStorageConfig{},
		}),
		melodyrueidiscache.NewModule(melodyrueidiscache.ModuleConfig{}),
	}
}
```

The first module opens the connection and keeps the sessions in Redis; the second keeps the cache there, over the same connection. `BootFailureFailsBoot` stops the start when Redis does not answer, instead of leaving it to the first request. The connection has no TLS: for a Redis on another machine, set `ProviderConfig.Client.TlsConfig`.

`newApplication` now declares the settings and registers the modules of Redis before its own. Replace `main.go`:

```go
package main

import (
	"context"
	nethttp "net/http"

	"example.com/shop/catalogue"
	"example.com/shop/shared"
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
	applicationConfig.EnvironmentKeys = shared.EnvironmentKeys()
	app := application.NewApplication(ctx, applicationConfig)

	for _, module := range shared.Modules(app.Configuration()) {
		app.RegisterModule(module)
	}
	app.RegisterModule(catalogue.NewModule(catalogue.NewRepository()))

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

Add these two lines to `.env`, and keep the ones it has:

```dotenv
APP_REDIS_ADDRESS=127.0.0.1:6379
MELODY_NAMESPACE=shop
```

The namespace begins every key, so two applications can use one Redis. A password goes in `.env.local`, as `APP_REDIS_PASSWORD`. Run `go mod tidy`, start the application and choose a currency. Restart it and ask again with the same cookie: the currency is still there. The handlers did not change.

## Before production

- Values go through JSON. In Redis a number in a session comes back as a `float64`, so keep an id as text.
- Run Redis with `maxmemory-policy noeviction`. Any other policy may remove a session to make room, and signs the user out.
- When a release changes the type of a cached value, change its key too, for example to `product:2:`. The old copies are still there.
- When Redis stops answering, a request that needs the session or the cache answers `503`.

## Next

- [CACHE.md](../package/CACHE.md) covers counters, namespaces and values that must not be kept.
- [SESSION.md](../package/SESSION.md) covers sessions that stay open while they are used, "remember me", and a file for a single server.
- The [Redis module](../../../integrations/rueidis/v4/README.md) also has locks, rate limits and tokens that every instance shares.
