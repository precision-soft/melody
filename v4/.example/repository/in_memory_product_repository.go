package repository

import (
    "errors"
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
    references sync.Mutex
    mutex      sync.RWMutex
    products   []*entity.Product
    mintFloor  string
}

/* a shallow copy: the entity pointers stay shared with the repository */
func (instance *inMemoryProductRepository) All(runtimeInstance melodycontainercontract.Runtime) ([]*entity.Product, error) {
    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.inMemoryProductRepository.All"); nil != refuseErr {
        return nil, refuseErr
    }

    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    return append([]*entity.Product{}, instance.products...), nil
}

func (instance *inMemoryProductRepository) Count(runtimeInstance melodycontainercontract.Runtime) (int, error) {
    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.inMemoryProductRepository.Count"); nil != refuseErr {
        return 0, refuseErr
    }

    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    return len(instance.products), nil
}

func (instance *inMemoryProductRepository) FindById(runtimeInstance melodycontainercontract.Runtime, id string) (*entity.Product, bool, error) {
    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.inMemoryProductRepository.FindById"); nil != refuseErr {
        return nil, false, refuseErr
    }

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

func (instance *inMemoryProductRepository) Create(runtimeInstance melodycontainercontract.Runtime, product *entity.Product) error {
    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.inMemoryProductRepository.Create"); nil != refuseErr {
        return refuseErr
    }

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

    now := kernelNow(runtimeInstance)
    if true == product.CreatedAt.IsZero() {
        product.CreatedAt = now
    }
    if true == product.UpdatedAt.IsZero() {
        product.UpdatedAt = now
    }
    if 0 == product.Version {
        product.Version = entity.ProductFirstVersion
    }

    instance.products = append(instance.products, product)
    instance.mintFloor = raisedFloor(instance.mintFloor, product.Id, "prod-")
    return nil
}

func (instance *inMemoryProductRepository) Update(runtimeInstance melodycontainercontract.Runtime, product *entity.Product, expectedVersion int64) (bool, error) {
    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.inMemoryProductRepository.Update"); nil != refuseErr {
        return false, refuseErr
    }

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

        if expectedVersion != existing.Version {
            return true, ErrProductVersionConflict
        }

        product.Version = expectedVersion + 1

        if true == product.CreatedAt.IsZero() {
            product.CreatedAt = existing.CreatedAt
        }

        if true == product.UpdatedAt.IsZero() {
            product.UpdatedAt = kernelNow(runtimeInstance)
        }

        /* the picture is ReplacePicture's to write */
        product.PictureKey = existing.PictureKey

        instance.products[index] = product
        return true, nil
    }

    return false, nil
}

func (instance *inMemoryProductRepository) DeleteById(runtimeInstance melodycontainercontract.Runtime, id string) (string, bool, error) {
    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.inMemoryProductRepository.DeleteById"); nil != refuseErr {
        return "", false, refuseErr
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    normalizedId := strings.TrimSpace(id)
    if "" == normalizedId {
        return "", false, fmt.Errorf("id is required")
    }

    for index, product := range instance.products {
        if nil == product {
            continue
        }

        if normalizedId != product.Id {
            continue
        }

        instance.products = append(instance.products[:index], instance.products[index+1:]...)
        return product.PictureKey, true, nil
    }

    return "", false, nil
}

func (instance *inMemoryProductRepository) ReplacePicture(runtimeInstance melodycontainercontract.Runtime, id string, createdAt time.Time, pictureKey string) (PictureReplacement, bool, error) {
    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.inMemoryProductRepository.ReplacePicture"); nil != refuseErr {
        return PictureReplacement{}, false, errors.Join(ErrPictureKeyNotRecorded, refuseErr)
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    for index, existing := range instance.products {
        if nil == existing || id != existing.Id {
            continue
        }

        /* a product deleted and created again under the same id since the caller read it is another product */
        if false == existing.CreatedAt.Equal(createdAt) {
            return PictureReplacement{}, false, nil
        }

        /* the stored entity is shared with concurrent readers, so the change lands on a copy */
        modified := *existing
        modified.PictureKey = pictureKey
        modified.UpdatedAt = kernelNow(runtimeInstance)
        instance.products[index] = &modified

        return PictureReplacement{Product: &modified, PreviousPictureKey: existing.PictureKey}, true, nil
    }

    return PictureReplacement{}, false, nil
}

func (instance *inMemoryProductRepository) CategorizedIn(runtimeInstance melodycontainercontract.Runtime, categoryId string) (bool, error) {
    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.inMemoryProductRepository.CategorizedIn"); nil != refuseErr {
        return false, refuseErr
    }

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

func (instance *inMemoryProductRepository) PricedIn(runtimeInstance melodycontainercontract.Runtime, currencyId string) (bool, error) {
    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.inMemoryProductRepository.PricedIn"); nil != refuseErr {
        return false, refuseErr
    }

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
