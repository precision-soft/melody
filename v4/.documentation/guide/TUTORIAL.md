# Tutorial: a product catalogue

Build a small JSON API with a service, validated input, clear errors, a CLI command and tests.

Start from the application of [Installation and first application](INSTALLATION.md). At the end, the application lists products, creates one, answers a clear error for bad input, and prints the catalogue in the terminal. The products live in memory, so they are gone when the process stops; replace the repository with one that uses a database when you need to keep them.

The code goes in one new package, `catalogue`:

| File                       | Holds                                        |
|----------------------------|----------------------------------------------|
| `catalogue/repository.go`  | the product and where products are kept      |
| `catalogue/handler.go`     | the HTTP handlers                            |
| `catalogue/command.go`     | the CLI command                              |
| `catalogue/module.go`      | what the package adds to the application     |

## Keep the products

A repository is a plain Go type. Requests run at the same time, so a mutex guards the slice.

Create `catalogue/repository.go`:

```go
package catalogue

import (
    "errors"
    "slices"
    "sync"
)

var ErrProductExists = errors.New("a product with this id exists")

type Product struct {
    Id    string `json:"id"`
    Name  string `json:"name"`
    Price int64  `json:"price"`
}

type Repository struct {
    mutex    sync.RWMutex
    products []Product
}

func NewRepository() *Repository {
    return &Repository{
        products: []Product{{Id: "tea", Name: "Green tea", Price: 1250}},
    }
}

func (instance *Repository) All() []Product {
    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    return slices.Clone(instance.products)
}

func (instance *Repository) Find(id string) (Product, bool) {
    for _, product := range instance.All() {
        if id == product.Id {
            return product, true
        }
    }

    return Product{}, false
}

func (instance *Repository) Add(product Product) error {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    for _, existing := range instance.products {
        if product.Id == existing.Id {
            return ErrProductExists
        }
    }

    instance.products = append(instance.products, product)

    return nil
}
```

The price is a whole number of cents, so no rounding error can enter it.

## Answer requests

Each handler takes the repository from the runtime, by its type. The runtime belongs to one request.

Create `catalogue/handler.go`:

```go
package catalogue

import (
    "errors"
    nethttp "net/http"

    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
)

type createProductBody struct {
    Id    string `json:"id" validate:"notBlank,max=40,regex=^[a-z0-9-]+$"`
    Name  string `json:"name" validate:"notBlank,max=120"`
    Price int64  `json:"price" validate:"greaterThan=0"`
}

func listProducts(
    runtimeInstance melodycontainercontract.Runtime,
    writer nethttp.ResponseWriter,
    request melodyhttpcontract.Request,
) (melodyhttpcontract.Response, error) {
    repository := melodyruntime.MustFromRuntimeByType[*Repository](runtimeInstance)

    return melodyhttp.JsonResponse(nethttp.StatusOK, repository.All())
}

func showProduct(
    runtimeInstance melodycontainercontract.Runtime,
    writer nethttp.ResponseWriter,
    request melodyhttpcontract.Request,
) (melodyhttpcontract.Response, error) {
    repository := melodyruntime.MustFromRuntimeByType[*Repository](runtimeInstance)

    id, _ := request.Parameter("id")
    product, found := repository.Find(id)
    if false == found {
        return nil, melodyexception.NotFound("no product has this id")
    }

    return melodyhttp.JsonResponse(nethttp.StatusOK, product)
}

func createProduct(
    runtimeInstance melodycontainercontract.Runtime,
    request melodyhttpcontract.Request,
    body createProductBody,
) (melodyhttpcontract.Response, error) {
    repository := melodyruntime.MustFromRuntimeByType[*Repository](runtimeInstance)

    product := Product{Id: body.Id, Name: body.Name, Price: body.Price}

    addErr := repository.Add(product)
    if true == errors.Is(addErr, ErrProductExists) {
        return nil, melodyexception.Conflict(addErr.Error())
    }
    if nil != addErr {
        return nil, addErr
    }

    return melodyhttp.JsonResponse(nethttp.StatusCreated, product)
}
```

`createProduct` receives a body that is already read and validated. An error made with [`exception`](../../exception/http_exception_new.go), such as `NotFound` or `Conflict`, is shown to the client with its status and message. Any other error is written to the log and answers `500`. In production the client sees no detail; with `MELODY_ENV=dev` the answer carries it.

## Add a command

Create `catalogue/command.go`:

```go
package catalogue

import (
    "fmt"

    melodyclicontract "github.com/precision-soft/melody/v4/cli/contract"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
)

type listCommand struct{}

func (instance *listCommand) Name() string {
    return "product:list"
}

func (instance *listCommand) Description() string {
    return "prints the products"
}

func (instance *listCommand) Flags() []melodyclicontract.Flag {
    return []melodyclicontract.Flag{}
}

func (instance *listCommand) Run(
    runtimeInstance melodycontainercontract.Runtime,
    commandContext *melodyclicontract.CommandContext,
) error {
    repository := melodyruntime.MustFromRuntimeByType[*Repository](runtimeInstance)

    for _, product := range repository.All() {
        _, writeErr := fmt.Fprintf(commandContext.Writer, "%s\t%s\t%d\n", product.Id, product.Name, product.Price)
        if nil != writeErr {
            return writeErr
        }
    }

    return nil
}
```

## Put it together in a module

A module says what a package adds to the application. Melody looks at the methods it has: [`RegisterServices`](../../application/contract/service_module.go), [`RegisterHttpRoutes`](../../application/contract/http_module.go) and [`RegisterCliCommands`](../../application/contract/cli_module.go) here.

Create `catalogue/module.go`:

```go
package catalogue

import (
    nethttp "net/http"

    melodyapplicationcontract "github.com/precision-soft/melody/v4/application/contract"
    melodycontainer "github.com/precision-soft/melody/v4/container"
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
    return "catalogue"
}

func (instance *Module) Description() string {
    return "the products of the shop"
}

func (instance *Module) RegisterServices(registrar melodyapplicationcontract.ServiceRegistrar) {
    melodycontainer.MustRegisterType[*Repository](
        registrar,
        func(resolver melodycontainercontract.Resolver) (*Repository, error) {
            return NewRepository(), nil
        },
        melodycontainer.RegisterOptions{},
    )
}

func (instance *Module) RegisterHttpRoutes(kernelInstance melodykernelcontract.Kernel) {
    router := kernelInstance.HttpRouter()

    router.Handle("/products", listProducts, melodyhttpcontract.RouteOptions{Name: "product.list", Methods: []string{nethttp.MethodGet}})
    router.Handle("/products/:id", showProduct, melodyhttpcontract.RouteOptions{Name: "product.show", Methods: []string{nethttp.MethodGet}})

    melodyhttp.HandleJson(
        router,
        "/products",
        createProduct,
        melodyhttpcontract.RouteOptions{Name: "product.create", Methods: []string{nethttp.MethodPost}},
        melodyhttp.JsonHandlerConfig{},
    )
}

func (instance *Module) RegisterCliCommands(
    kernelInstance melodykernelcontract.Kernel,
    registrar melodyapplicationcontract.CliCommandRegistrar,
) {
    registrar.AddCliCommand(melodyapplicationcontract.CliCommandRegistration{Command: &listCommand{}})
}
```

The container builds the repository once, when it is first needed, and hands the same one to every request.

Now register the module. Replace `main.go`:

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

    app.RegisterModule(catalogue.NewModule())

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
curl http://localhost:8080/products
curl -X POST http://localhost:8080/products -H 'Content-Type: application/json' -d '{"id":"coffee","name":"Coffee","price":2300}'
curl http://localhost:8080/products/coffee
```

```json
[{"id":"tea","name":"Green tea","price":1250}]
{"id":"coffee","name":"Coffee","price":2300}
{"id":"coffee","name":"Coffee","price":2300}
```

Send values the rules refuse:

```bash
curl -X POST http://localhost:8080/products -H 'Content-Type: application/json' -d '{"id":"Bad id","name":"","price":0}'
```

The answer has status 400 and names each field; it is shown here on several lines, and `curl` prints it on one. The `requestId` is also in the log, next to the request:

```json
{
    "error": {"message": "validation failed"},
    "requestId": "4b5ebfe0-4afc-40aa-ac4a-554941074d59",
    "status": 400,
    "time": "2027-01-10T09:30:00Z",
    "validationErrors": [
        {"field": "id", "message": "this field does not match the required pattern", "code": "regexMismatch"},
        {"field": "name", "message": "this field is required", "code": "isBlank"},
        {"field": "price", "message": "value must be greater than 0", "code": "smallerThan", "context": {"actual": 0, "min": 0}}
    ]
}
```

The command runs in its own process, so it prints the products a new repository starts with, not the one you just added:

```bash
go run . product:list
```

```text
tea	Green tea	1250
```

Melody also prints a line when a command starts and one when it finishes. `go run . --help` lists every command, the framework's included.

## Test it

The test uses `newTestHandler` and `send` from the first guide.

Create `catalogue_test.go`:

```go
package main

import (
    nethttp "net/http"
    "strings"
    "testing"
)

func TestCatalogue(t *testing.T) {
    handler := newTestHandler(t)

    steps := []struct {
        name     string
        method   string
        path     string
        body     string
        status   int
        contains string
    }{
        {"lists the products", nethttp.MethodGet, "/products", "", nethttp.StatusOK, "Green tea"},
        {"creates a product", nethttp.MethodPost, "/products", `{"id":"coffee","name":"Coffee","price":2300}`, nethttp.StatusCreated, "coffee"},
        {"shows the new product", nethttp.MethodGet, "/products/coffee", "", nethttp.StatusOK, "2300"},
        {"refuses a second one with the id", nethttp.MethodPost, "/products", `{"id":"coffee","name":"Coffee","price":2300}`, nethttp.StatusConflict, "exists"},
        {"refuses invalid values", nethttp.MethodPost, "/products", `{"id":"Bad id","name":"","price":0}`, nethttp.StatusBadRequest, "isBlank"},
        {"answers 404 for an unknown id", nethttp.MethodGet, "/products/none", "", nethttp.StatusNotFound, "no product has this id"},
    }

    for _, step := range steps {
        t.Run(step.name, func(t *testing.T) {
            answer := send(handler, step.method, step.path, step.body)

            if step.status != answer.Code || false == strings.Contains(answer.Body.String(), step.contains) {
                t.Fatalf("expected status %d with %q, got %d: %s", step.status, step.contains, answer.Code, answer.Body.String())
            }
        })
    }
}
```

```bash
go test ./...
```

## Next

- [HTTP.md](../package/HTTP.md): route patterns, middleware, files and streams.
- [VALIDATION.md](../package/VALIDATION.md): every rule a `validate` tag accepts.
- [CONTAINER.md](../package/CONTAINER.md): services that need other services, and services that live for one request.
