package repository

import (
    "context"
    "fmt"
    "strings"

    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/persistence"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
)

const (
    ServiceProductRepository = "service.example.product_repository"
)

type ProductRepository interface {
    All(runtimeInstance melodycontainercontract.Runtime) ([]*entity.Product, error)

    Count(runtimeInstance melodycontainercontract.Runtime) (int, error)

    FindById(runtimeInstance melodycontainercontract.Runtime, id string) (*entity.Product, bool, error)

    Create(runtimeInstance melodycontainercontract.Runtime, product *entity.Product) error

    Update(runtimeInstance melodycontainercontract.Runtime, product *entity.Product) (bool, error)

    DeleteById(runtimeInstance melodycontainercontract.Runtime, id string) (bool, error)

    PricedIn(runtimeInstance melodycontainercontract.Runtime, currencyId string) (bool, error)

    CategorizedIn(runtimeInstance melodycontainercontract.Runtime, categoryId string) (bool, error)

    HoldingReferences(action func() error) error
}

func MustGetProductRepository(ctx context.Context, resolver melodycontainercontract.Resolver) ProductRepository {
    return melodycontainer.MustFromResolver[ProductRepository](ctx, resolver, ServiceProductRepository)
}

//melody:service ServiceProductRepository
func NewProductRepository(storage *persistence.CatalogStorage, catalogSchema *persistence.CatalogSchema) (ProductRepository, error) {
    if false == storage.IsPersistent() {
        return newInMemoryProductRepository(storage.SeedsNomenclature()), nil
    }

    return newBunProductRepository(storage), nil
}

func validateProduct(product *entity.Product) error {
    if nil == product {
        return fmt.Errorf("product is required")
    }

    if "" == strings.TrimSpace(product.Name) {
        return fmt.Errorf("name is required")
    }

    if "" == strings.TrimSpace(product.Description) {
        return fmt.Errorf("description is required")
    }

    if "" == strings.TrimSpace(product.CategoryId) {
        return fmt.Errorf("category id is required")
    }

    if "" == strings.TrimSpace(product.CurrencyId) {
        return fmt.Errorf("currency id is required")
    }

    if 0 > product.Price {
        return fmt.Errorf("price must be >= 0")
    }

    /* written as the negation of below, so a NaN, which compares false either way, is refused too */
    if false == (product.Price < ProductPriceBound) {
        return fmt.Errorf("price must be below %d", int64(ProductPriceBound))
    }

    if 0 > product.Stock {
        return fmt.Errorf("stock must be >= 0")
    }

    return nil
}

/* the read rounds to the cent by multiplying by a hundred, which past this bound overflows to +Inf */
const ProductPriceBound = 1_000_000_000_000

func nextProductId(existingIdList []string) string {
    return fmt.Sprintf("prod-%d", highestIdSuffix(existingIdList, "prod-")+1)
}
