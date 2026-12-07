package repository

import (
    "context"
    "errors"
    "fmt"
    "strings"
    "time"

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

    /* Update writes the product's details when the stored version is expectedVersion, raising it by one, and refuses with ErrProductVersionConflict when another save landed since */
    Update(runtimeInstance melodycontainercontract.Runtime, product *entity.Product, expectedVersion int64) (bool, error)

    /* DeleteById answers the deleted product's picture key beside whether a product was deleted */
    DeleteById(runtimeInstance melodycontainercontract.Runtime, id string) (string, bool, error)

    /* ReplacePicture stores the key as the picture of the product created at createdAt and answers the key it replaced, the details of the product left as they are; a product of that id created at another instant is answered not found. An error that is ErrPictureKeyNotRecorded failed before the key could be committed; any other may have followed the commit. */
    ReplacePicture(runtimeInstance melodycontainercontract.Runtime, id string, createdAt time.Time, pictureKey string) (PictureReplacement, bool, error)

    PricedIn(runtimeInstance melodycontainercontract.Runtime, currencyId string) (bool, error)

    CategorizedIn(runtimeInstance melodycontainercontract.Runtime, categoryId string) (bool, error)

    HoldingReferences(action func() error) error
}

/* ErrPictureKeyNotRecorded marks a ReplacePicture failure known to precede the commit, so the key is recorded on no row */
var ErrProductVersionConflict = errors.New("the product was saved by another editor since it was read")

var ErrPictureKeyNotRecorded = errors.New("the picture key was not recorded")

type PictureReplacement struct {
    Product            *entity.Product
    PreviousPictureKey string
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
