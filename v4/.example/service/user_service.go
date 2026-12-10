package service

import (
    "context"
    "errors"
    "slices"
    "strings"

    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/event"
    examplejournal "github.com/precision-soft/melody/v4/.example/journal"
    "github.com/precision-soft/melody/v4/.example/repository"
    "github.com/precision-soft/melody/v4/.example/security"
    melodybound "github.com/precision-soft/melody/v4/bound"
    melodycache "github.com/precision-soft/melody/v4/cache"
    melodycachecontract "github.com/precision-soft/melody/v4/cache/contract"
    "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyeventcontract "github.com/precision-soft/melody/v4/event/contract"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    melodylogging "github.com/precision-soft/melody/v4/logging"
)

const (
    ServiceUserService = "service.example.user_service"
)

//melody:service ServiceUserService
func NewUserService(
    userRepository repository.UserRepository,
    cacheInstance melodycachecontract.Cache,
    eventDispatcher melodyeventcontract.EventDispatcher,
) *UserService {
    return &UserService{
        userRepository:  userRepository,
        cache:           cacheInstance,
        eventDispatcher: eventDispatcher,
    }
}

/* unlike the catalogue services, a failed event after the commit is answered: its listeners release tokens and enrollment */
type UserService struct {
    userRepository  repository.UserRepository
    cache           melodycachecontract.Cache
    eventDispatcher melodyeventcontract.EventDispatcher
}

func (instance *UserService) List(runtimeInstance melodycontainercontract.Runtime) ([]*entity.UserProfile, error) {
    users, rememberErr := melodycache.Remember(
        melodycache.For(runtimeInstance, instance.cache),
        CacheKeyUserList,
        melodycache.RememberOptions{
            Ttl: melodybound.Of(entityCacheTtl),
        },
        func(flightRuntime melodycontainercontract.Runtime, _ *melodycache.RememberItem) ([]*entity.UserProfile, error) {
            users, allErr := instance.userRepository.All(flightRuntime)
            if nil != allErr {
                return nil, allErr
            }

            profileList := make([]*entity.UserProfile, 0, len(users))
            for _, user := range users {
                if nil != user {
                    profileList = append(profileList, user.Profile())
                }
            }

            return profileList, nil
        },
    )
    if nil != rememberErr {
        return nil, rememberErr
    }

    return users, nil
}

func (instance *UserService) FindById(runtimeInstance melodycontainercontract.Runtime, id string) (*entity.UserProfile, bool, error) {
    /* an identifier no cache key can carry names no row, so it is answered as absent without asking the cache */
    if false == CacheSafeIdentifier(id) {
        return nil, false, nil
    }

    cacheKey := CacheKeyUserById(id)

    cached, rememberErr := rememberEntityOrAbsence(
        melodycache.For(runtimeInstance, instance.cache),
        cacheKey,
        func(flightRuntime melodycontainercontract.Runtime) (*entity.UserProfile, error) {
            user, found, findErr := instance.userRepository.FindById(flightRuntime, id)
            if nil != findErr {
                return nil, findErr
            }

            /* the collation pads trailing spaces, so a row found for another spelling is answered absent */
            if false == found || id != user.Id {
                return nil, nil
            }

            return user.Profile(), nil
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

func (instance *UserService) findByUsernameUncached(runtimeInstance melodycontainercontract.Runtime, username string) (*entity.User, bool, error) {
    normalizedUsername := repository.NormalizedUsername(username)
    if false == CacheSafeIdentifier(normalizedUsername) {
        return nil, false, nil
    }

    return instance.userRepository.FindByUsername(runtimeInstance, normalizedUsername)
}

func (instance *UserService) FindByUsername(runtimeInstance melodycontainercontract.Runtime, username string) (*entity.UserProfile, bool, error) {
    /* CacheSafeIdentifier also refuses the empty spelling; a name longer than the table holds is answered absent */
    normalizedUsername := repository.NormalizedUsername(username)
    if false == CacheSafeIdentifier(normalizedUsername) {
        return nil, false, nil
    }

    cacheKey := CacheKeyUserByUsername(normalizedUsername)

    cached, rememberErr := rememberEntityOrAbsence(
        melodycache.For(runtimeInstance, instance.cache),
        cacheKey,
        func(flightRuntime melodycontainercontract.Runtime) (*entity.UserProfile, error) {
            user, found, findErr := instance.userRepository.FindByUsername(flightRuntime, normalizedUsername)
            if nil != findErr {
                return nil, findErr
            }

            if false == found {
                return nil, nil
            }

            return user.Profile(), nil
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

func (instance *UserService) Create(
    runtimeInstance melodycontainercontract.Runtime,
    userId string,
    username string,
    email string,
    passwordHash string,
    roles []string,
) (*entity.User, error) {
    user := entity.NewUser(userId, username, email, passwordHash, roles)

    createErr := instance.userRepository.Create(WriteRuntime(runtimeInstance), user)
    if nil != createErr {
        return nil, createErr
    }

    dropErr := instance.dropCachedAccount(detachedRuntime(runtimeInstance, runtimeInstance.Context()), user.Id, user.Username)

    /* a creation revokes nothing, so its dispatch refuses nothing */
    _ = dispatchCommittedAfterDrop(runtimeInstance, instance.eventDispatcher, event.EventUserCreated, event.NewUserCreatedEvent(user), user.Id, dropErr)

    return user, nil
}

func (instance *UserService) GrantRole(
    runtimeInstance melodycontainercontract.Runtime,
    userId string,
    role string,
) (*entity.User, repository.GrantRoleOutcome, error) {
    ctx := WriteContext(runtimeInstance)

    account, outcome, grantErr := instance.userRepository.GrantRole(WriteRuntime(runtimeInstance), userId, role)
    if nil != grantErr {
        return nil, outcome, grantErr
    }

    if repository.GrantRoleAlreadyHeld == outcome {
        if nil == account {
            return account, outcome, nil
        }

        if dropErr := instance.dropCachedAccount(detachedRuntime(runtimeInstance, ctx), account.Id, account.Username); nil != dropErr {
            return nil, outcome, dropErr
        }

        return account, outcome, nil
    }

    if repository.GrantRoleGranted != outcome {
        return nil, outcome, nil
    }

    dropErr := instance.dropCachedAccount(detachedRuntime(runtimeInstance, ctx), account.Id, account.Username)

    updatedEvent := event.NewUserUpdatedEvent(account, account.Username)
    _, dispatchErr := instance.eventDispatcher.DispatchName(
        runtimeInstance,
        event.EventUserUpdated,
        updatedEvent,
    )
    if nil != dropErr || nil != dispatchErr {
        return account, outcome, errors.Join(dropErr, dispatchErr)
    }

    return account, outcome, nil
}

func (instance *UserService) dropCachedAccount(runtimeInstance melodycontainercontract.Runtime, id string, usernameList ...string) error {
    keyList := []string{CacheKeyUserById(id), CacheKeyUserList}
    for _, username := range usernameList {
        normalizedUsername := repository.NormalizedUsername(username)
        if false == CacheSafeIdentifier(normalizedUsername) {
            continue
        }

        if key := CacheKeyUserByUsername(normalizedUsername); false == slices.Contains(keyList, key) {
            keyList = append(keyList, key)
        }
    }

    boundCache := melodycache.For(runtimeInstance, instance.cache)
    dropErrList := make([]error, 0)
    for _, key := range keyList {
        if deleteErr := boundCache.Delete(key); nil != deleteErr {
            dropErrList = append(dropErrList, deleteErr)
        }
    }

    return errors.Join(dropErrList...)
}

func (instance *UserService) Update(
    runtimeInstance melodycontainercontract.Runtime,
    userId string,
    change repository.UserChange,
    guard repository.UserGuard,
) (*entity.User, bool, error) {
    before, after, updateErr := instance.userRepository.Update(WriteRuntime(runtimeInstance), userId, change, guard)
    if nil != updateErr {
        return nil, false, updateErr
    }

    if nil == before {
        return nil, false, nil
    }

    dropErr := instance.dropCachedAccount(detachedRuntime(runtimeInstance, runtimeInstance.Context()), after.Id, before.Username, after.Username)

    updatedEvent := event.NewUserUpdatedEvent(after, before.Username)
    if before.Password != after.Password {
        updatedEvent.MarkPasswordChanged()
    }

    /* compared through the hierarchy: a promotion that replaces ROLE_EDITOR with ROLE_ADMIN takes no grant away */
    roleHierarchy := security.NewRoleHierarchy()
    grantedAfter := roleHierarchy.ExpandRoles(after.Roles)
    for _, role := range roleHierarchy.ExpandRoles(before.Roles) {
        if false == slices.Contains(grantedAfter, role) {
            updatedEvent.MarkRolesReduced()

            break
        }
    }

    /* the update committed: a revocation the store refused is answered beside the saved account, never as a refused update */
    if revokeErr := dispatchCommittedAfterDrop(runtimeInstance, instance.eventDispatcher, event.EventUserUpdated, updatedEvent, after.Id, dropErr); nil != revokeErr {
        return after, true, revokeErr
    }

    return after, true, nil
}

func (instance *UserService) DeleteById(
    runtimeInstance melodycontainercontract.Runtime,
    userId string,
    guard repository.UserGuard,
) (bool, error) {
    removed, deleteErr := instance.userRepository.DeleteById(WriteRuntime(runtimeInstance), userId, guard)
    if nil != deleteErr {
        return false, deleteErr
    }

    if nil == removed {
        return false, nil
    }

    dropErr := instance.dropCachedAccount(detachedRuntime(runtimeInstance, runtimeInstance.Context()), removed.Id, removed.Username)

    /* the deletion committed: a revocation the store refused is answered beside it, never as a refused deletion */
    if revokeErr := dispatchCommittedAfterDrop(runtimeInstance, instance.eventDispatcher, event.EventUserDeleted, event.NewUserDeletedEvent(removed.Id, removed.Username), removed.Id, dropErr); nil != revokeErr {
        return true, revokeErr
    }

    return true, nil
}

func (instance *UserService) FindByUsernameInDirectory(runtimeInstance melodycontainercontract.Runtime, username string) (*entity.User, bool, error) {
    normalizedUsername := strings.TrimSpace(username)
    if "" == normalizedUsername {
        return nil, false, nil
    }

    return instance.findByUsernameUncached(runtimeInstance, normalizedUsername)
}

/* PasswordMatchesById checks the password of the account a session names, read uncached so a change made elsewhere is seen at once */
func (instance *UserService) PasswordMatchesById(runtimeInstance melodycontainercontract.Runtime, id string, password string) (bool, error) {
    if "" == password || false == CacheSafeIdentifier(id) {
        return false, nil
    }

    user, found, findErr := instance.userRepository.FindById(runtimeInstance, id)
    if nil != findErr {
        return false, findErr
    }

    if false == found || id != user.Id {
        security.DummyPasswordMatch(password)

        return false, nil
    }

    return security.PasswordMatches(user.Password, password), nil
}

func (instance *UserService) AuthenticateByUsernameAndPassword(
    runtimeInstance melodycontainercontract.Runtime,
    username string,
    password string,
) (*entity.User, bool, error) {
    normalizedUsername := strings.TrimSpace(username)
    if "" == normalizedUsername {
        return nil, false, nil
    }

    if "" == password {
        return nil, false, nil
    }

    user, found, findErr := instance.findByUsernameUncached(runtimeInstance, normalizedUsername)
    if nil != findErr {
        return nil, false, findErr
    }
    if false == found {
        /* an absent username spends a bcrypt comparison too, so the timing does not reveal which usernames exist */
        security.DummyPasswordMatch(password)

        return nil, false, nil
    }

    if false == security.PasswordMatches(user.Password, password) {
        return nil, false, nil
    }

    /* refused as a wrong password is, so the answer never confirms the password of an account that holds no role */
    if 0 == len(user.Roles) {
        examplejournal.LoggerOr(runtimeInstance, melodylogging.EmergencyLogger()).Warning(
            "a sign-in with the right password was refused: the account holds no role",
            exceptioncontract.Context{"userId": user.Id},
        )

        return nil, false, nil
    }

    return user, true, nil
}

func MustGetUserService(ctx context.Context, resolver melodycontainercontract.Resolver) *UserService {
    return container.MustFromResolver[*UserService](
        ctx,
        resolver,
        ServiceUserService,
    )
}
