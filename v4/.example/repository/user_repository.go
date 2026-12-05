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
    ServiceUserRepository = "service.example.user_repository"
)

type UserRepository interface {
    All(runtimeInstance melodycontainercontract.Runtime) ([]*entity.User, error)

    FindById(runtimeInstance melodycontainercontract.Runtime, id string) (*entity.User, bool, error)

    FindByUsername(runtimeInstance melodycontainercontract.Runtime, username string) (*entity.User, bool, error)

    Create(runtimeInstance melodycontainercontract.Runtime, user *entity.User) error

    Update(runtimeInstance melodycontainercontract.Runtime, id string, change UserChange, guard UserGuard) (*entity.User, *entity.User, error)

    GrantRole(runtimeInstance melodycontainercontract.Runtime, id string, role string) (*entity.User, GrantRoleOutcome, error)

    DeleteById(runtimeInstance melodycontainercontract.Runtime, id string, guard UserGuard) (*entity.User, error)
}

type UserChange struct {
    Username     *string
    PasswordHash *string
    Roles        []string
}

func (instance UserChange) applyTo(current *entity.User) *entity.User {
    changed := *current
    changed.Roles = append([]string{}, current.Roles...)

    if nil != instance.Username {
        changed.Username = *instance.Username
    }

    if nil != instance.PasswordHash {
        changed.Password = *instance.PasswordHash
    }

    if nil != instance.Roles {
        changed.Roles = append([]string{}, instance.Roles...)
    }

    return &changed
}

type UserGuard func(current *entity.User) error

func admittedBy(guard UserGuard, current *entity.User) error {
    if nil == guard {
        return nil
    }

    return guard(current)
}

type GrantRoleOutcome int

const (
    GrantRoleAccountAbsent GrantRoleOutcome = iota
    GrantRoleAlreadyHeld
    GrantRoleGranted
)

func holdsRole(roles []string, role string) bool {
    for _, held := range roles {
        if role == held {
            return true
        }
    }

    return false
}

func MustGetUserRepository(ctx context.Context, resolver melodycontainercontract.Resolver) UserRepository {
    return melodycontainer.MustFromResolver[UserRepository](ctx, resolver, ServiceUserRepository)
}

//melody:service ServiceUserRepository
func NewUserRepository(storage *persistence.CatalogStorage, catalogSchema *persistence.CatalogSchema) (UserRepository, error) {
    if false == storage.IsPersistent() {
        return newInMemoryUserRepository(storage.SeedsAccounts()), nil
    }

    return newBunUserRepository(storage), nil
}

func validateUser(user *entity.User) error {
    if nil == user {
        return fmt.Errorf("user is required")
    }

    if "" == strings.TrimSpace(user.Username) {
        return fmt.Errorf("username is required")
    }

    if "" == strings.TrimSpace(user.Password) {
        return fmt.Errorf("password hash is required")
    }

    return nil
}

func nextUserId(existingIdList []string) string {
    return fmt.Sprintf("user-%d", highestIdSuffix(existingIdList, "user-")+1)
}

func NormalizedUsername(username string) string {
    return strings.ToLower(strings.TrimSpace(username))
}
