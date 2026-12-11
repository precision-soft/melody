package service

import (
    "context"
    "errors"
    "time"

    examplecache "github.com/precision-soft/melody/v4/.example/cache"
    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/event"
    "github.com/precision-soft/melody/v4/.example/repository"
    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/cache"
    melodycachecontract "github.com/precision-soft/melody/v4/cache/contract"
    melodyclockcontract "github.com/precision-soft/melody/v4/clock/contract"
    "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyeventcontract "github.com/precision-soft/melody/v4/event/contract"
)

const (
    ServiceProductService = "service.example.product_service"
)

//melody:service ServiceProductService
func NewProductService(
    productRepository repository.ProductRepository,
    categoryService *CategoryService,
    currencyService *CurrencyService,
    cacheInstance examplecache.CatalogueCache,
    viewCache examplecache.ProductViewCache,
    eventDispatcher melodyeventcontract.EventDispatcher,
    clockInstance melodyclockcontract.Clock,
    productViewsWindow time.Duration,
) *ProductService {
    return &ProductService{
        productRepository:  productRepository,
        categoryService:    categoryService,
        currencyService:    currencyService,
        cache:              cacheInstance,
        viewCache:          viewCache,
        eventDispatcher:    eventDispatcher,
        clock:              clockInstance,
        productViewsWindow: productViewsWindow,
    }
}

type ProductService struct {
    productRepository repository.ProductRepository
    categoryService   *CategoryService
    currencyService   *CurrencyService
    cache             melodycachecontract.Cache
    /* the view counters live in the product view store, whose keys carry no layout token */
    viewCache         melodycachecontract.Cache
    eventDispatcher   melodyeventcontract.EventDispatcher
    clock             melodyclockcontract.Clock

    productViewsWindow time.Duration
}

type ProductViews struct {
    Total int64
    Daily int64
}

func (instance *ProductService) List(runtimeInstance melodycontainercontract.Runtime) ([]*entity.Product, error) {
    products, rememberErr := cache.Remember(
        cache.For(runtimeInstance, instance.cache),
        CacheKeyProductList,
        cache.RememberOptions{
            Ttl: bound.Of(entityCacheTtl),
        },
        func(flightRuntime melodycontainercontract.Runtime, _ *cache.RememberItem) ([]*entity.Product, error) {
            return instance.productRepository.All(flightRuntime)
        },
    )
    if nil != rememberErr {
        return nil, rememberErr
    }

    return products, nil
}

/* uncached, unlike List: a count is one cheap statement */
func (instance *ProductService) Count(runtimeInstance melodycontainercontract.Runtime) (int, error) {
    return instance.productRepository.Count(runtimeInstance)
}

func (instance *ProductService) FindById(runtimeInstance melodycontainercontract.Runtime, id string) (*entity.Product, bool, error) {
    /* an identifier no cache key can carry names no row, so it is answered as absent without asking the cache */
    if false == CacheSafeIdentifier(id) {
        return nil, false, nil
    }

    cacheKey := CacheKeyProductById(id)

    cached, rememberErr := rememberEntityOrAbsence(
        cache.For(runtimeInstance, instance.cache),
        cacheKey,
        func(flightRuntime melodycontainercontract.Runtime) (*entity.Product, error) {
            product, found, findErr := instance.productRepository.FindById(flightRuntime, id)
            if nil != findErr {
                return nil, findErr
            }

            /* the collation pads trailing spaces, so a row found for another spelling is answered absent */
            if false == found || id != product.Id {
                return nil, nil
            }

            return product, nil
        },
    )
    if nil != rememberErr {
        return nil, false, rememberErr
    }

    if nil == cached {
        return nil, false, nil
    }

    return cached, true, nil
}

func (instance *ProductService) refuseUnknownReferences(runtimeInstance melodycontainercontract.Runtime, categoryId string, currencyId string) error {
    if _, found, findErr := instance.categoryService.categoryRepository.FindById(runtimeInstance, categoryId); nil != findErr || false == found {
        if nil != findErr {
            return findErr
        }

        return repository.ErrUnknownCategory
    }

    if _, found, findErr := instance.currencyService.currencyRepository.FindById(runtimeInstance, currencyId); nil != findErr || false == found {
        if nil != findErr {
            return findErr
        }

        return repository.ErrUnknownCurrency
    }

    return nil
}

func (instance *ProductService) RecordView(runtimeInstance melodycontainercontract.Runtime, id string) (ProductViews, error) {
    boundCache := cache.For(runtimeInstance, instance.viewCache)

    total, totalErr := boundCache.Increment(CacheKeyProductViews(id), 1, melodycachecontract.CounterOptions{Ttl: bound.UnlimitedDuration()})
    if nil != totalErr {
        return ProductViews{}, totalErr
    }

    daily, dailyErr := boundCache.Increment(CacheKeyProductDailyViews(id), 1, melodycachecontract.CounterOptions{Ttl: bound.Of(instance.productViewsWindow)})
    if nil != dailyErr {
        return ProductViews{}, dailyErr
    }

    /* a delete committed since the read may have dropped the counters before these increments recreated them: read after them, it is seen here, or its listener drops them after */
    _, stillFound, findErr := instance.productRepository.FindById(runtimeInstance, id)
    if nil != findErr {
        return ProductViews{Total: total, Daily: daily}, nil
    }

    if false == stillFound {
        dropErr := errors.Join(boundCache.Delete(CacheKeyProductViews(id)), boundCache.Delete(CacheKeyProductDailyViews(id)))

        return ProductViews{}, dropErr
    }

    return ProductViews{Total: total, Daily: daily}, nil
}

func (instance *ProductService) Views(runtimeInstance melodycontainercontract.Runtime, id string) (ProductViews, error) {
    boundCache := cache.For(runtimeInstance, instance.viewCache)

    total, _, totalErr := boundCache.GetCounter(CacheKeyProductViews(id))
    if nil != totalErr {
        return ProductViews{}, totalErr
    }

    daily, _, dailyErr := boundCache.GetCounter(CacheKeyProductDailyViews(id))
    if nil != dailyErr {
        return ProductViews{}, dailyErr
    }

    return ProductViews{Total: total, Daily: daily}, nil
}

func (instance *ProductService) ViewsWindow() time.Duration {
    return instance.productViewsWindow
}

func (instance *ProductService) Create(
    runtimeInstance melodycontainercontract.Runtime,
    productId string,
    name string,
    description string,
    categoryId string,
    price float64,
    currencyId string,
    stock int64,
) (*entity.Product, error) {
    now := instance.clock.Now().UTC()
    product := entity.NewProduct(
        productId,
        name,
        description,
        categoryId,
        price,
        currencyId,
        stock,
        now,
        now,
    )

    /* the reference check and the write are one step against a concurrent delete of what the product names */
    writeRuntime := WriteRuntime(runtimeInstance)
    createErr := instance.productRepository.HoldingReferences(func() error {
        if referenceErr := instance.refuseUnknownReferences(writeRuntime, categoryId, currencyId); nil != referenceErr {
            return referenceErr
        }

        return instance.productRepository.Create(writeRuntime, product)
    })
    if nil != createErr {
        return nil, createErr
    }

    dispatchCommitted(runtimeInstance, instance.eventDispatcher, instance.cache, event.EventProductCreated, event.NewProductCreatedEvent(product), product.Id, CacheKeyProductList, CacheKeyProductById(product.Id))

    return product, nil
}

func (instance *ProductService) Update(
    runtimeInstance melodycontainercontract.Runtime,
    id string,
    name string,
    description string,
    categoryId string,
    price float64,
    currencyId string,
    stock int64,
    expectedVersion int64,
) (*entity.Product, bool, error) {
    writeRuntime := WriteRuntime(runtimeInstance)

    product, found, findErr := instance.productRepository.FindById(writeRuntime, id)
    if nil != findErr {
        return nil, false, findErr
    }

    if false == found {
        return nil, false, nil
    }

    /* the in-memory entity is shared with concurrent readers, so the changes land on a copy */
    modified := *product
    modified.Name = name
    modified.Description = description
    modified.CategoryId = categoryId
    modified.Price = price
    modified.CurrencyId = currencyId
    modified.Stock = stock
    modified.UpdatedAt = instance.clock.Now().UTC()

    updated := false

    /* the reference check and the write are one step against a concurrent delete of what the product names */
    updateErr := instance.productRepository.HoldingReferences(func() error {
        if referenceErr := instance.refuseUnknownReferences(writeRuntime, categoryId, currencyId); nil != referenceErr {
            return referenceErr
        }

        var writeErr error
        updated, writeErr = instance.productRepository.Update(writeRuntime, &modified, expectedVersion)

        return writeErr
    })
    if nil != updateErr {
        return nil, updated, updateErr
    }
    if false == updated {
        return nil, false, nil
    }

    dispatchCommitted(runtimeInstance, instance.eventDispatcher, instance.cache, event.EventProductUpdated, event.NewProductUpdatedEvent(&modified), modified.Id, CacheKeyProductList, CacheKeyProductById(modified.Id))

    return &modified, true, nil
}

/* DeleteById deletes the product; a picture the store fails to delete is left behind and journaled. */
func (instance *ProductService) DeleteById(
    runtimeInstance melodycontainercontract.Runtime,
    pictureStorageSource ProductPictureStorageSource,
    productId string,
) (bool, error) {
    pictureKey, deleted, deleteErr := instance.productRepository.DeleteById(WriteRuntime(runtimeInstance), productId)
    if nil != deleteErr {
        return false, deleteErr
    }
    if false == deleted {
        return false, nil
    }

    /* the view counters live in the product view store, apart from the catalogue's cache */
    dispatchCommittedAcross(
        runtimeInstance,
        instance.eventDispatcher,
        event.EventProductDeleted,
        event.NewProductDeletedEvent(productId),
        productId,
        committedCacheKeys{cache: instance.cache, keys: []string{CacheKeyProductList, CacheKeyProductById(productId)}},
        committedCacheKeys{cache: instance.viewCache, keys: []string{CacheKeyProductViews(productId), CacheKeyProductDailyViews(productId)}},
    )

    if "" != pictureKey {
        deleteProductPictureFrom(runtimeInstance, pictureStorageSource, productId, pictureKey)
    }

    return true, nil
}

func MustGetProductService(ctx context.Context, resolver melodycontainercontract.Resolver) *ProductService {
    return container.MustFromResolver[*ProductService](
        ctx,
        resolver,
        ServiceProductService,
    )
}
