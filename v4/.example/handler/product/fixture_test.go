package product

import (
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
    "bytes"
    "context"
    "io"
    nethttp "net/http"
    "net/http/httptest"
    "testing"
    "time"

    examplecache "github.com/precision-soft/melody/v4/.example/cache"
    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/persistence"
    "github.com/precision-soft/melody/v4/.example/repository"
    "github.com/precision-soft/melody/v4/.example/service"
    examplevalidation "github.com/precision-soft/melody/v4/.example/validation"
    melodybound "github.com/precision-soft/melody/v4/bound"
    melodycache "github.com/precision-soft/melody/v4/cache"
    melodycachecontract "github.com/precision-soft/melody/v4/cache/contract"
    melodyclock "github.com/precision-soft/melody/v4/clock"
    melodyconfig "github.com/precision-soft/melody/v4/config"
    melodyconfigcontract "github.com/precision-soft/melody/v4/config/contract"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyevent "github.com/precision-soft/melody/v4/event"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodyhttpcontract "github.com/precision-soft/melody/v4/http/contract"
    melodylogging "github.com/precision-soft/melody/v4/logging"
    melodyloggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    melodysecurity "github.com/precision-soft/melody/v4/security"
    melodyserializer "github.com/precision-soft/melody/v4/serializer"
    melodyserializercontract "github.com/precision-soft/melody/v4/serializer/contract"
    melodystorage "github.com/precision-soft/melody/v4/storage"
    melodystoragecontract "github.com/precision-soft/melody/v4/storage/contract"
    melodyvalidation "github.com/precision-soft/melody/v4/validation"
)

type stubEnvironmentSource struct {
    values map[string]string
}

func (instance *stubEnvironmentSource) Load(ctx context.Context) (map[string]string, error) {
    return instance.values, nil
}

type productDoorFixture struct {
    container            melodycontainercontract.Container
    productRepository    repository.ProductRepository
    cache                melodycachecontract.Cache
    requestContext       context.Context
    pictureDirectory     string
    pictureStorageHandle *melodycontainer.LazyService[melodystoragecontract.Storage]
}

type productDoorStores struct {
    products   repository.ProductRepository
    categories repository.CategoryRepository
    currencies repository.CurrencyRepository
}

func newProductDoorFixture(t *testing.T) *productDoorFixture {
    t.Helper()

    return newProductDoorFixtureOver(t, func(stores productDoorStores) productDoorStores {
        return stores
    })
}

func newProductDoorFixtureOver(t *testing.T, wrap func(stores productDoorStores) productDoorStores) *productDoorFixture {
    t.Helper()

    environment, environmentErr := melodyconfig.NewEnvironment(context.Background(), &stubEnvironmentSource{
        values: map[string]string{melodyconfig.EnvironmentNameKey: melodyconfig.EnvironmentProduction},
    })
    if nil != environmentErr {
        t.Fatalf("new environment: %v", environmentErr)
    }

    configuration, configurationErr := melodyconfig.NewConfiguration(environment, "/tmp/melody", melodyconfig.ConfigurationConfig{})
    if nil != configurationErr {
        t.Fatalf("new configuration: %v", configurationErr)
    }

    storage := persistence.NewCatalogStorage(nil)

    productRepository, productRepositoryErr := repository.NewProductRepository(storage, &persistence.CatalogSchema{})
    if nil != productRepositoryErr {
        t.Fatalf("build the product repository: %v", productRepositoryErr)
    }

    categoryRepository, categoryRepositoryErr := repository.NewCategoryRepository(storage, &persistence.CatalogSchema{})
    if nil != categoryRepositoryErr {
        t.Fatalf("build the category repository: %v", categoryRepositoryErr)
    }

    currencyRepository, currencyRepositoryErr := repository.NewCurrencyRepository(storage, &persistence.CatalogSchema{})
    if nil != currencyRepositoryErr {
        t.Fatalf("build the currency repository: %v", currencyRepositoryErr)
    }

    stores := wrap(productDoorStores{
        products:   productRepository,
        categories: categoryRepository,
        currencies: currencyRepository,
    })

    clockInstance := melodyclock.NewSystemClock()
    cacheInstance := melodycache.NewManager(
        melodycache.NewInMemoryBackend(melodycache.InMemoryBackendConfig{MaxItems: melodybound.Of(128), CleanupInterval: melodybound.Of(time.Minute), Clock: clockInstance}),
        examplecache.NewGobSerializer(),
        melodycache.ManagerConfig{OwnsBackend: true},
    )
    dispatcher := melodyevent.NewEventDispatcher(melodyevent.EventDispatcherConfig{Clock: clockInstance})
    categoryService := service.NewCategoryService(stores.categories, stores.products, cacheInstance, dispatcher)
    currencyService := service.NewCurrencyService(stores.currencies, stores.products, cacheInstance, dispatcher, clockInstance)
    productService := service.NewProductService(stores.products, categoryService, currencyService, cacheInstance, dispatcher, clockInstance, time.Hour)

    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    t.Cleanup(func() { _ = containerInstance.CloseWithContext(context.Background()) })

    melodycontainer.MustRegister(
        containerInstance,
        melodyconfig.ServiceConfig,
        func(resolver melodycontainercontract.Resolver) (melodyconfigcontract.Configuration, error) {
            return configuration, nil
        },
        melodycontainer.RegisterOptions{},
    )
    melodycontainer.MustRegister(
        containerInstance,
        melodyvalidation.ServiceValidator,
        func(resolver melodycontainercontract.Resolver) (*melodyvalidation.Validator, error) {
            return examplevalidation.NewValidator(), nil
        },
        melodycontainer.RegisterOptions{},
    )
    melodycontainer.MustRegister(
        containerInstance,
        melodyserializer.ServiceSerializerManager,
        func(resolver melodycontainercontract.Resolver) (*melodyserializer.SerializerManager, error) {
            return melodyserializer.NewSerializerManager(
                map[string]melodyserializercontract.Serializer{
                    melodyserializer.MimeApplicationJson: melodyserializer.NewJsonSerializer(),
                },
                melodyserializer.SerializerManagerConfig{},
            )
        },
        melodycontainer.RegisterOptions{},
    )
    melodycontainer.MustRegister(
        containerInstance,
        melodylogging.ServiceLogger,
        func(resolver melodycontainercontract.Resolver) (melodyloggingcontract.Logger, error) {
            return melodylogging.NewNopLogger(), nil
        },
        melodycontainer.RegisterOptions{},
    )
    melodycontainer.MustRegister(
        containerInstance,
        service.ServiceProductService,
        func(resolver melodycontainercontract.Resolver) (*service.ProductService, error) {
            return productService, nil
        },
        melodycontainer.RegisterOptions{},
    )
    melodycontainer.MustRegister(
        containerInstance,
        service.ServiceCategoryService,
        func(resolver melodycontainercontract.Resolver) (*service.CategoryService, error) {
            return categoryService, nil
        },
        melodycontainer.RegisterOptions{},
    )
    melodycontainer.MustRegister(
        containerInstance,
        service.ServiceCurrencyService,
        func(resolver melodycontainercontract.Resolver) (*service.CurrencyService, error) {
            return currencyService, nil
        },
        melodycontainer.RegisterOptions{},
    )

    pictureDirectory := t.TempDir()
    melodycontainer.MustRegister(
        containerInstance,
        melodystorage.ServiceStorage,
        func(resolver melodycontainercontract.Resolver) (melodystoragecontract.Storage, error) {
            return melodystorage.NewLocalStorage(pictureDirectory, melodystorage.LocalStorageConfig{}), nil
        },
        melodycontainer.RegisterOptions{},
    )

    return &productDoorFixture{
        container:            containerInstance,
        productRepository:    productRepository,
        cache:                cacheInstance,
        requestContext:       context.Background(),
        pictureDirectory:     pictureDirectory,
        pictureStorageHandle: melodycontainer.Lazy[melodystoragecontract.Storage](containerInstance, melodystorage.ServiceStorage),
    }
}

func (instance *productDoorFixture) call(t *testing.T, handler melodyhttpcontract.Handler, method string, body string, parameters map[string]string) (int, string) {
    t.Helper()

    return instance.callAt(t, handler, method, "/products/api/", body, parameters)
}

func (instance *productDoorFixture) callAt(t *testing.T, handler melodyhttpcontract.Handler, method string, target string, body string, parameters map[string]string) (int, string) {
    t.Helper()

    httpRequest := httptest.NewRequest(method, target, bytes.NewBufferString(body))
    httpRequest.Header.Set("Content-Type", "application/json")
    httpRequest.Header.Set("Accept", "application/json")

    status, _, responseBody := instance.serve(t, handler, httpRequest, []string{entity.RoleUser, entity.RoleEditor}, parameters)

    return status, responseBody
}

/* serve hands the request to the door under a signed-in viewer holding the roles, and answers the status, the headers and the body */
func (instance *productDoorFixture) serve(t *testing.T, handler melodyhttpcontract.Handler, httpRequest *nethttp.Request, roleList []string, parameters map[string]string) (int, nethttp.Header, string) {
    t.Helper()

    runtimeInstance := melodyruntime.NewRequest(instance.requestContext, instance.container.NewScope())

    firewall := melodysecurity.NewCompiledFirewall(melodysecurity.CompiledFirewallConfig{
        TokenSource:        melodysecurity.NewResolverTokenSource(func(melodycontainercontract.Runtime, melodyhttpcontract.Request) (melodysecuritycontract.Token, error) { return melodysecurity.NewAnonymousToken(), nil }, melodysecurity.ResolverTokenSourceConfig{}),
        Name:               "main",
        Matcher:            melodysecurity.NewPathPrefixMatcher("/"),
        MatcherDescription: "prefix /",
    })

    melodysecurity.SecurityContextSetOnRuntime(
        runtimeInstance,
        melodysecurity.NewSecurityContext(firewall, melodysecurity.NewAuthenticatedToken("user-2", roleList, nil)),
    )

    request := melodyhttp.NewRequest(
        httpRequest,
        runtimeInstance,
        melodyhttp.RequestConfig{
            RouteParameters: parameters,
            RequestContext:  melodyhttp.NewRequestContext("product-door-test", time.Now()),
        },
    )

    response, handlerErr := handler(runtimeInstance, httptest.NewRecorder(), request)
    if nil != handlerErr {
        t.Fatalf("the door failed: %v", handlerErr)
    }

    if nil == response {
        t.Fatalf("expected a response")
    }

    reader := response.BodyReader()
    if closer, closes := reader.(io.Closer); true == closes {
        defer closer.Close()
    }

    if nil == reader {
        return response.StatusCode(), response.Headers(), ""
    }

    buffer := &bytes.Buffer{}
    if _, copyErr := buffer.ReadFrom(reader); nil != copyErr {
        t.Fatalf("read body: %v", copyErr)
    }

    return response.StatusCode(), response.Headers(), buffer.String()
}

func (instance *productDoorFixture) stored(t *testing.T, id string) (*entity.Product, bool) {
    t.Helper()

    product, found, findErr := instance.productRepository.FindById(exampleTestRuntime(), id)
    if nil != findErr {
        t.Fatalf("read product %s: %v", id, findErr)
    }

    return product, found
}

type stalledProductRepository struct {
    repository.ProductRepository
}

func (instance *stalledProductRepository) All(runtimeInstance melodycontainercontract.Runtime) ([]*entity.Product, error) {
    ctx := runtimeInstance.Context()

    return nil, waitForTheCallerContext(ctx)
}

func (instance *stalledProductRepository) FindById(runtimeInstance melodycontainercontract.Runtime, id string) (*entity.Product, bool, error) {
    ctx := runtimeInstance.Context()

    return nil, false, waitForTheCallerContext(ctx)
}

type stalledCategoryRepository struct {
    repository.CategoryRepository
}

func (instance *stalledCategoryRepository) All(runtimeInstance melodycontainercontract.Runtime) ([]*entity.Category, error) {
    ctx := runtimeInstance.Context()

    return nil, waitForTheCallerContext(ctx)
}

type stalledCurrencyRepository struct {
    repository.CurrencyRepository
}

func (instance *stalledCurrencyRepository) All(runtimeInstance melodycontainercontract.Runtime) ([]*entity.Currency, error) {
    ctx := runtimeInstance.Context()

    return nil, waitForTheCallerContext(ctx)
}

func waitForTheCallerContext(ctx context.Context) error {
    select {
    case <-ctx.Done():
        return ctx.Err()
    case <-time.After(5 * time.Second):
        return nil
    }
}

func endedRequestContext() context.Context {
    ctx, cancel := context.WithCancel(context.Background())
    cancel()

    return ctx
}

func primeProduct(t *testing.T, fixture *productDoorFixture, id string) {
    t.Helper()

    product, found := fixture.stored(t, id)
    if false == found {
        t.Fatalf("product %s is not seeded", id)
    }

    if setErr := fixture.cache.Set(exampleTestRuntime(), service.CacheKeyProductById(id), product, melodybound.UnlimitedDuration(), melodycachecontract.SetOptions{}); nil != setErr {
        t.Fatalf("prime the product: %v", setErr)
    }
}

func exampleTestRuntime() melodycontainercontract.Runtime {
    return exampleTestRuntimeUnder(context.Background())
}

func exampleTestRuntimeUnder(ctx context.Context) melodycontainercontract.Runtime {
    return melodyruntime.NewRun(ctx, melodycontainer.NewContainer(melodycontainer.ContainerConfig{}).NewScope())
}
