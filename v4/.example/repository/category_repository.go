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
    ServiceCategoryRepository = "service.example.category_repository"
)

type CategoryRepository interface {
    All(runtimeInstance melodycontainercontract.Runtime) ([]*entity.Category, error)

    FindById(runtimeInstance melodycontainercontract.Runtime, id string) (*entity.Category, bool, error)

    Create(runtimeInstance melodycontainercontract.Runtime, category *entity.Category) error

    Update(runtimeInstance melodycontainercontract.Runtime, category *entity.Category) (bool, error)

    DeleteById(runtimeInstance melodycontainercontract.Runtime, id string) (bool, error)
}

func MustGetCategoryRepository(ctx context.Context, resolver melodycontainercontract.Resolver) CategoryRepository {
    return melodycontainer.MustFromResolver[CategoryRepository](ctx, resolver, ServiceCategoryRepository)
}

//melody:service ServiceCategoryRepository
func NewCategoryRepository(storage *persistence.CatalogStorage, catalogSchema *persistence.CatalogSchema) (CategoryRepository, error) {
    if false == storage.IsPersistent() {
        return newInMemoryCategoryRepository(storage.SeedsNomenclature()), nil
    }

    return newBunCategoryRepository(storage.Database()), nil
}

func validateCategory(category *entity.Category) error {
    if nil == category {
        return fmt.Errorf("category is required")
    }

    if "" == strings.TrimSpace(category.Name) {
        return fmt.Errorf("name is required")
    }

    return nil
}

func nextCategoryId(existingIdList []string) string {
    return fmt.Sprintf("cat-%d", highestIdSuffix(existingIdList, "cat-")+1)
}
