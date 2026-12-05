package repository

import (
    "context"
    "fmt"
    "strings"
    "sync"
    "time"

    "github.com/precision-soft/melody/v4/.example/entity"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
)

func newInMemoryProductRepository(seedsNomenclature bool) ProductRepository {
    products := []*entity.Product{}
    if true == seedsNomenclature {
        products = seedProductList(time.Now())
    }

    identifierList := make([]string, 0, len(products))
    for _, product := range products {
        identifierList = append(identifierList, product.Id)
    }

    return &inMemoryProductRepository{products: products, mintFloor: seededFloor(identifierList, "prod-")}
}

type inMemoryProductRepository struct {
    /* references is the catalogue lock HoldingReferences takes, outside every repository's own mutex */
    references sync.Mutex
    mutex      sync.RWMutex
    products   []*entity.Product
    /* mintFloor is the highest identifier this repository ever stored, see raisedFloor */
    mintFloor string
}

/* the slice is a shallow copy: the entity pointers stay shared with the repository, so a caller that mutates an entity in place bypasses the lock */
func (instance *inMemoryProductRepository) All(ctx context.Context) ([]*entity.Product, error) {
    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    return append([]*entity.Product{}, instance.products...), nil
}

func (instance *inMemoryProductRepository) FindById(ctx context.Context, id string) (*entity.Product, bool, error) {
    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    product, found := instance.findByIdLocked(id)

    return product, found, nil
}

func (instance *inMemoryProductRepository) findByIdLocked(id string) (*entity.Product, bool) {
    for _, product := range instance.products {
        if nil == product {
            continue
        }

        if id == product.Id {
            return product, true
        }
    }

    return nil, false
}

func (instance *inMemoryProductRepository) Create(ctx context.Context, product *entity.Product) error {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    validationErr := validateProduct(product)
    if nil != validationErr {
        return validationErr
    }

    if ceilingErr := refuseIdentifierAtCeiling(product.Id, "prod-"); nil != ceilingErr {
        return ceilingErr
    }

    if "" == strings.TrimSpace(product.Id) {
        product.Id = nextProductId(append(instance.identifierListLocked(), instance.mintFloor))
    }

    _, exists := instance.findByIdLocked(product.Id)
    if true == exists {
        return ErrIdAlreadyExists
    }

    now := time.Now()
    if true == product.CreatedAt.IsZero() {
        product.CreatedAt = now
    }
    if true == product.UpdatedAt.IsZero() {
        product.UpdatedAt = now
    }

    instance.products = append(instance.products, product)
    instance.mintFloor = raisedFloor(instance.mintFloor, product.Id, "prod-")
    return nil
}

func (instance *inMemoryProductRepository) Update(ctx context.Context, product *entity.Product) (bool, error) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    validationErr := validateProduct(product)
    if nil != validationErr {
        return false, validationErr
    }

    id := strings.TrimSpace(product.Id)
    if "" == id {
        return false, fmt.Errorf("id is required")
    }

    for index, existing := range instance.products {
        if nil == existing {
            continue
        }

        if id != existing.Id {
            continue
        }

        if true == product.CreatedAt.IsZero() {
            product.CreatedAt = existing.CreatedAt
        }

        if true == product.UpdatedAt.IsZero() {
            product.UpdatedAt = time.Now()
        }

        instance.products[index] = product
        return true, nil
    }

    return false, nil
}

func (instance *inMemoryProductRepository) DeleteById(runtimeInstance melodycontainercontract.Runtime, id string) (bool, error) {
    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.inMemoryProductRepository.DeleteById"); nil != refuseErr {
        return false, refuseErr
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    normalizedId := strings.TrimSpace(id)
    if "" == normalizedId {
        return false, fmt.Errorf("id is required")
    }

    for index, product := range instance.products {
        if nil == product {
            continue
        }

        if normalizedId != product.Id {
            continue
        }

        instance.products = append(instance.products[:index], instance.products[index+1:]...)
        return true, nil
    }

    return false, nil
}

func (instance *inMemoryProductRepository) CategorizedIn(ctx context.Context, categoryId string) (bool, error) {
    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    for _, product := range instance.products {
        if nil != product && categoryId == product.CategoryId {
            return true, nil
        }
    }

    return false, nil
}

func (instance *inMemoryProductRepository) HoldingReferences(action func() error) error {
    instance.references.Lock()
    defer instance.references.Unlock()

    return action()
}

func (instance *inMemoryProductRepository) PricedIn(ctx context.Context, currencyId string) (bool, error) {
    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    for _, product := range instance.products {
        if nil != product && currencyId == product.CurrencyId {
            return true, nil
        }
    }

    return false, nil
}

func (instance *inMemoryProductRepository) identifierListLocked() []string {
    identifierList := make([]string, 0, len(instance.products))

    for _, product := range instance.products {
        if nil == product {
            continue
        }

        identifierList = append(identifierList, product.Id)
    }

    return identifierList
}

var _ ProductRepository = (*inMemoryProductRepository)(nil)
