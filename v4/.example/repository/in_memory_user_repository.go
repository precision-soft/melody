package repository

import (
    "fmt"
    "strings"
    "sync"

    "github.com/precision-soft/melody/v4/.example/entity"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
)

func newInMemoryUserRepository(seedsAccounts bool) UserRepository {
    if false == seedsAccounts {
        return &inMemoryUserRepository{users: []*entity.User{}}
    }

    users := seedUserList()

    identifierList := make([]string, 0, len(users))
    for _, user := range users {
        identifierList = append(identifierList, user.Id)
    }

    return &inMemoryUserRepository{users: users, mintFloor: seededFloor(identifierList, "user-")}
}

type inMemoryUserRepository struct {
    mutex sync.RWMutex
    users []*entity.User
    mintFloor string
    deletedIds map[string]struct{}
}

/* a shallow copy: the entity pointers stay shared with the repository */
func (instance *inMemoryUserRepository) All(runtimeInstance melodycontainercontract.Runtime) ([]*entity.User, error) {
    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.inMemoryUserRepository.All"); nil != refuseErr {
        return nil, refuseErr
    }

    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    return append([]*entity.User{}, instance.users...), nil
}

func (instance *inMemoryUserRepository) Create(runtimeInstance melodycontainercontract.Runtime, user *entity.User) error {
    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.inMemoryUserRepository.Create"); nil != refuseErr {
        return refuseErr
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    validationErr := validateUser(user)
    if nil != validationErr {
        return validationErr
    }

    _, usernameExists := instance.findByUsernameLocked(user.Username)
    if true == usernameExists {
        return ErrUsernameAlreadyExists
    }

    user.Email = NormalizedEmail(user.Email)
    if true == instance.emailTakenByAnotherLocked(user.Email, "") {
        return ErrEmailAlreadyExists
    }

    if ceilingErr := refuseIdentifierAtCeiling(user.Id, "user-"); nil != ceilingErr {
        return ceilingErr
    }

    if "" == strings.TrimSpace(user.Id) {
        user.Id = nextUserId(append(instance.identifierListLocked(), instance.mintFloor))
    }

    if _, occupied := instance.findByIdLocked(user.Id); true == occupied {
        return ErrIdAlreadyExists
    }

    instance.users = append(instance.users, user)
    instance.mintFloor = raisedFloor(instance.mintFloor, user.Id, "user-")

    return nil
}

func (instance *inMemoryUserRepository) Update(runtimeInstance melodycontainercontract.Runtime, id string, change UserChange, guard UserGuard) (*entity.User, *entity.User, error) {
    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.inMemoryUserRepository.Update"); nil != refuseErr {
        return nil, nil, refuseErr
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    trimmedId := strings.TrimSpace(id)
    if "" == trimmedId {
        return nil, nil, fmt.Errorf("id is required")
    }

    for index, existing := range instance.users {
        if nil == existing || trimmedId != existing.Id {
            continue
        }

        if guardErr := admittedBy(guard, existing); nil != guardErr {
            return nil, nil, guardErr
        }

        changed := change.applyTo(existing)

        validationErr := validateUser(changed)
        if nil != validationErr {
            return nil, nil, validationErr
        }

        if true == instance.usernameTakenByAnotherLocked(changed.Username, trimmedId) {
            return nil, nil, ErrUsernameAlreadyExists
        }

        changed.Email = NormalizedEmail(changed.Email)
        if true == instance.emailTakenByAnotherLocked(changed.Email, trimmedId) {
            return nil, nil, ErrEmailAlreadyExists
        }

        before := *existing
        before.Roles = append([]string{}, existing.Roles...)
        instance.users[index] = changed

        /* the caller receives a copy: the stored value is shared with every reader */
        answered := *changed
        answered.Roles = append([]string{}, changed.Roles...)

        return &before, &answered, nil
    }

    return nil, nil, nil
}

func (instance *inMemoryUserRepository) GrantRole(runtimeInstance melodycontainercontract.Runtime, id string, role string) (*entity.User, GrantRoleOutcome, error) {
    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.inMemoryUserRepository.GrantRole"); nil != refuseErr {
        return nil, GrantRoleAccountAbsent, refuseErr
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    trimmedId := strings.TrimSpace(id)
    if "" == trimmedId {
        return nil, GrantRoleAccountAbsent, fmt.Errorf("id is required")
    }

    for index, existing := range instance.users {
        if nil == existing || trimmedId != existing.Id {
            continue
        }

        if true == holdsRole(existing.Roles, role) {
            held := *existing
            held.Roles = append([]string{}, existing.Roles...)

            return &held, GrantRoleAlreadyHeld, nil
        }

        granted := *existing
        granted.Roles = append(append([]string{}, existing.Roles...), role)
        instance.users[index] = &granted

        /* the caller receives a copy: the stored value is shared with every reader */
        answered := granted
        answered.Roles = append([]string{}, granted.Roles...)

        return &answered, GrantRoleGranted, nil
    }

    return nil, GrantRoleAccountAbsent, nil
}

func (instance *inMemoryUserRepository) DeleteById(runtimeInstance melodycontainercontract.Runtime, id string, guard UserGuard) (*entity.User, error) {
    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.inMemoryUserRepository.DeleteById"); nil != refuseErr {
        return nil, refuseErr
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    trimmedId := strings.TrimSpace(id)
    if "" == trimmedId {
        return nil, fmt.Errorf("id is required")
    }

    for index, user := range instance.users {
        if nil == user || trimmedId != user.Id {
            continue
        }

        if guardErr := admittedBy(guard, user); nil != guardErr {
            return nil, guardErr
        }

        instance.users = append(instance.users[:index], instance.users[index+1:]...)

        if nil == instance.deletedIds {
            instance.deletedIds = map[string]struct{}{}
        }
        instance.deletedIds[trimmedId] = struct{}{}

        removed := *user
        removed.Roles = append([]string{}, user.Roles...)

        return &removed, nil
    }

    return nil, nil
}

func (instance *inMemoryUserRepository) FindById(runtimeInstance melodycontainercontract.Runtime, id string) (*entity.User, bool, error) {
    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.inMemoryUserRepository.FindById"); nil != refuseErr {
        return nil, false, refuseErr
    }

    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    user, found := instance.findByIdLocked(id)

    return user, found, nil
}

func (instance *inMemoryUserRepository) findByIdLocked(id string) (*entity.User, bool) {
    for _, user := range instance.users {
        if nil == user {
            continue
        }

        if id == user.Id {
            return user, true
        }
    }

    return nil, false
}

func (instance *inMemoryUserRepository) FindByUsername(runtimeInstance melodycontainercontract.Runtime, username string) (*entity.User, bool, error) {
    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.inMemoryUserRepository.FindByUsername"); nil != refuseErr {
        return nil, false, refuseErr
    }

    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    user, found := instance.findByUsernameLocked(username)

    return user, found, nil
}

func (instance *inMemoryUserRepository) findByUsernameLocked(username string) (*entity.User, bool) {
    wanted := NormalizedUsername(username)

    if "" == wanted {
        return nil, false
    }

    for _, user := range instance.users {
        if nil == user {
            continue
        }

        if wanted == NormalizedUsername(user.Username) {
            return user, true
        }
    }

    return nil, false
}

func (instance *inMemoryUserRepository) identifierListLocked() []string {
    identifierList := make([]string, 0, len(instance.users))

    for _, user := range instance.users {
        if nil == user {
            continue
        }

        identifierList = append(identifierList, user.Id)
    }

    return identifierList
}

func (instance *inMemoryUserRepository) usernameTakenByAnotherLocked(username string, excludedId string) bool {
    wanted := NormalizedUsername(username)
    if "" == wanted {
        return false
    }

    for _, user := range instance.users {
        if nil == user {
            continue
        }

        if excludedId == user.Id {
            continue
        }

        if wanted == NormalizedUsername(user.Username) {
            return true
        }
    }

    return false
}

func (instance *inMemoryUserRepository) emailTakenByAnotherLocked(email string, excludedId string) bool {
    for _, user := range instance.users {
        if nil == user || excludedId == user.Id {
            continue
        }

        if email == NormalizedEmail(user.Email) {
            return true
        }
    }

    return false
}

var _ UserRepository = (*inMemoryUserRepository)(nil)

func (instance *inMemoryUserRepository) DeletedAccountRecorded(runtimeInstance melodycontainercontract.Runtime, id string) (bool, error) {
    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.inMemoryUserRepository.DeletedAccountRecorded"); nil != refuseErr {
        return false, refuseErr
    }

    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    _, deleted := instance.deletedIds[strings.TrimSpace(id)]

    return deleted, nil
}
