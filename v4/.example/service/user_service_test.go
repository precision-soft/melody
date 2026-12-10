package service

import (
    "context"
    "errors"
    "fmt"
    "slices"
    "strings"
    "testing"
    "time"

    examplecache "github.com/precision-soft/melody/v4/.example/cache"
    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/event"
    "github.com/precision-soft/melody/v4/.example/persistence"
    "github.com/precision-soft/melody/v4/.example/repository"
    "github.com/precision-soft/melody/v4/.example/security"
    melodybound "github.com/precision-soft/melody/v4/bound"
    melodycache "github.com/precision-soft/melody/v4/cache"
    melodycachecontract "github.com/precision-soft/melody/v4/cache/contract"
    melodyclock "github.com/precision-soft/melody/v4/clock"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyevent "github.com/precision-soft/melody/v4/event"
    melodyeventcontract "github.com/precision-soft/melody/v4/event/contract"
    melodylogging "github.com/precision-soft/melody/v4/logging"
    melodyloggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

func TestUserService_FindByUsernameAnswersANameTheTableCannotHoldAsAbsent(t *testing.T) {
    backend := melodycache.NewInMemoryBackend(melodycache.InMemoryBackendConfig{CleanupInterval: melodybound.Of(time.Minute), Clock: melodyclock.NewSystemClock()})
    manager := melodycache.NewManager(backend, examplecache.NewGobSerializer(), melodycache.ManagerConfig{OwnsBackend: true})
    t.Cleanup(func() { _ = manager.CloseWithContext(context.Background()) })

    userRepository, repositoryErr := repository.NewUserRepository(persistence.NewCatalogStorage(nil).WithAccountSeed(), &persistence.CatalogSchema{})
    if nil != repositoryErr {
        t.Fatalf("unexpected repository error: %v", repositoryErr)
    }

    userService := NewUserService(userRepository, manager, nil)

    for _, username := range []string{strings.Repeat("a", 1000), strings.Repeat("é", 167), strings.Repeat("😀", 84), strings.Repeat("a", 256)} {
        user, found, findErr := userService.FindByUsername(exampleTestRuntime(), username)
        if nil != findErr || true == found || nil != user {
            t.Fatalf("expected a %d-byte name to be answered as absent without an error, got found=%v err=%v", len(username), found, findErr)
        }
    }

    if _, found, findErr := userService.FindById(exampleTestRuntime(), strings.Repeat("😀", 84)); nil != findErr || true == found {
        t.Fatalf("expected an id the key grammar refuses to be answered as absent without an error, got found=%v err=%v", found, findErr)
    }

    user, found, findErr := userService.FindByUsername(exampleTestRuntime(), "admin")
    if nil != findErr || false == found || nil == user {
        t.Fatalf("expected the seeded administrator to stay reachable, got found=%v err=%v", found, findErr)
    }
}

func TestUserService_AuthenticateAdmitsTheRightPasswordRefusesAWrongOneAndPaysForAnAbsentUser(t *testing.T) {
    backend := melodycache.NewInMemoryBackend(melodycache.InMemoryBackendConfig{CleanupInterval: melodybound.Of(time.Minute), Clock: melodyclock.NewSystemClock()})
    manager := melodycache.NewManager(backend, examplecache.NewGobSerializer(), melodycache.ManagerConfig{OwnsBackend: true})
    t.Cleanup(func() { _ = manager.CloseWithContext(context.Background()) })

    userRepository, repositoryErr := repository.NewUserRepository(persistence.NewCatalogStorage(nil).WithAccountSeed(), &persistence.CatalogSchema{})
    if nil != repositoryErr {
        t.Fatalf("unexpected repository error: %v", repositoryErr)
    }

    userService := NewUserService(userRepository, manager, nil)

    user, authenticated, authenticateErr := userService.AuthenticateByUsernameAndPassword(exampleTestRuntime(), "admin", "admin")
    if nil != authenticateErr || false == authenticated || nil == user || "admin" != user.Username {
        t.Fatalf("expected the seeded administrator to sign in with its password, got authenticated=%v user=%v err=%v", authenticated, user, authenticateErr)
    }

    user, authenticated, authenticateErr = userService.AuthenticateByUsernameAndPassword(exampleTestRuntime(), "admin", "not-the-password")
    if nil != authenticateErr || true == authenticated || nil != user {
        t.Fatalf("expected a wrong password to be refused without an error, got authenticated=%v user=%v err=%v", authenticated, user, authenticateErr)
    }

    startedAt := time.Now()
    user, authenticated, authenticateErr = userService.AuthenticateByUsernameAndPassword(exampleTestRuntime(), "nobody-of-that-name", "anything")
    absentCost := time.Since(startedAt)
    if nil != authenticateErr || true == authenticated || nil != user {
        t.Fatalf("expected an absent username to be refused without an error, got authenticated=%v user=%v err=%v", authenticated, user, authenticateErr)
    }
    if 5*time.Millisecond > absentCost {
        t.Fatalf("expected an absent username to pay a real comparison, but it was refused in %v", absentCost)
    }
}

func TestUserService_AuthenticateReadsTheAccountPastTheCache(t *testing.T) {
    backend := melodycache.NewInMemoryBackend(melodycache.InMemoryBackendConfig{CleanupInterval: melodybound.Of(time.Minute), Clock: melodyclock.NewSystemClock()})
    manager := melodycache.NewManager(backend, examplecache.NewGobSerializer(), melodycache.ManagerConfig{OwnsBackend: true})
    t.Cleanup(func() { _ = manager.CloseWithContext(context.Background()) })

    userRepository, repositoryErr := repository.NewUserRepository(persistence.NewCatalogStorage(nil).WithAccountSeed(), &persistence.CatalogSchema{})
    if nil != repositoryErr {
        t.Fatalf("unexpected repository error: %v", repositoryErr)
    }

    userService := NewUserService(userRepository, manager, nil)

    cached, found, findErr := userService.FindByUsername(exampleTestRuntime(), "editor")
    if nil != findErr || false == found {
        t.Fatalf("expected the seeded editor to be cached, got found=%v err=%v", found, findErr)
    }

    replacementHash := security.MustHashPassword("replacement-password")
    if before, _, updateErr := userRepository.Update(exampleTestRuntime(), cached.Id, repository.UserChange{PasswordHash: &replacementHash}, nil); nil != updateErr || nil == before {
        t.Fatalf("expected the password change to land, got before=%v err=%v", before, updateErr)
    }

    if _, authenticated, authenticateErr := userService.AuthenticateByUsernameAndPassword(exampleTestRuntime(), "editor", "editor"); nil != authenticateErr || true == authenticated {
        t.Fatalf("expected the password the cache still holds to be refused, got authenticated=%v err=%v", authenticated, authenticateErr)
    }

    if _, authenticated, authenticateErr := userService.AuthenticateByUsernameAndPassword(exampleTestRuntime(), "editor", "replacement-password"); nil != authenticateErr || false == authenticated {
        t.Fatalf("expected the current password to sign in, got authenticated=%v err=%v", authenticated, authenticateErr)
    }

    if removed, deleteErr := userRepository.DeleteById(exampleTestRuntime(), cached.Id, nil); nil != deleteErr || nil == removed {
        t.Fatalf("expected the deletion to land, got removed=%v err=%v", removed, deleteErr)
    }

    if _, authenticated, authenticateErr := userService.AuthenticateByUsernameAndPassword(exampleTestRuntime(), "editor", "replacement-password"); nil != authenticateErr || true == authenticated {
        t.Fatalf("expected a deleted account to be refused, got authenticated=%v err=%v", authenticated, authenticateErr)
    }
}

type rolelessUsernameRepository struct {
    repository.UserRepository
}

func (instance *rolelessUsernameRepository) FindByUsername(runtimeInstance melodycontainercontract.Runtime, username string) (*entity.User, bool, error) {
    user, found, findErr := instance.UserRepository.FindByUsername(runtimeInstance, username)
    if nil == user {
        return user, found, findErr
    }

    roleless := *user
    roleless.Roles = nil

    return &roleless, found, findErr
}

func TestUserService_AuthenticateRefusesARolelessAccountAsAWrongPassword(t *testing.T) {
    backend := melodycache.NewInMemoryBackend(melodycache.InMemoryBackendConfig{CleanupInterval: melodybound.Of(time.Minute), Clock: melodyclock.NewSystemClock()})
    manager := melodycache.NewManager(backend, examplecache.NewGobSerializer(), melodycache.ManagerConfig{OwnsBackend: true})
    t.Cleanup(func() { _ = manager.CloseWithContext(context.Background()) })

    userRepository, repositoryErr := repository.NewUserRepository(persistence.NewCatalogStorage(nil).WithAccountSeed(), &persistence.CatalogSchema{})
    if nil != repositoryErr {
        t.Fatalf("unexpected repository error: %v", repositoryErr)
    }

    userService := NewUserService(&rolelessUsernameRepository{UserRepository: userRepository}, manager, nil)

    for _, password := range []string{"editor", "not-the-password"} {
        user, authenticated, authenticateErr := userService.AuthenticateByUsernameAndPassword(exampleTestRuntime(), "editor", password)
        if nil != authenticateErr || true == authenticated || nil != user {
            t.Fatalf("expected a roleless account to be refused like a wrong password, without an error, for %q, got authenticated=%v user=%v err=%v", password, authenticated, user, authenticateErr)
        }
    }
}

type failingUsernameRepository struct {
    repository.UserRepository
}

func (instance *failingUsernameRepository) FindByUsername(runtimeInstance melodycontainercontract.Runtime, username string) (*entity.User, bool, error) {
    return nil, false, errors.New("the repository was asked")
}

func TestUserService_AuthenticateAnswersANameTheTableCannotHoldBeforeTheRepository(t *testing.T) {
    userService := NewUserService(&failingUsernameRepository{}, nil, nil)

    user, authenticated, authenticateErr := userService.AuthenticateByUsernameAndPassword(exampleTestRuntime(), strings.Repeat("a", 256), "anything")
    if nil != authenticateErr || true == authenticated || nil != user {
        t.Fatalf("expected the name to be answered as absent without asking the repository, got authenticated=%v err=%v", authenticated, authenticateErr)
    }
}

func TestUserService_GrantRoleTellsTheListeners(t *testing.T) {
    userRepository, repositoryErr := repository.NewUserRepository(persistence.NewCatalogStorage(nil).WithAccountSeed(), &persistence.CatalogSchema{})
    if nil != repositoryErr {
        t.Fatalf("unexpected repository error: %v", repositoryErr)
    }

    clockInstance := melodyclock.NewSystemClock()
    dispatcher := newRecordingDispatcher(clockInstance, event.EventUserUpdated)

    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    t.Cleanup(func() { _ = containerInstance.CloseWithContext(context.Background()) })
    melodycontainer.MustRegister(
        containerInstance,
        melodylogging.ServiceLogger,
        func(resolver melodycontainercontract.Resolver) (melodyloggingcontract.Logger, error) {
            return melodylogging.NewNopLogger(), nil
        },
        melodycontainer.RegisterOptions{},
    )
    runtimeInstance := melodyruntime.NewRun(context.Background(), containerInstance.NewScope())

    userService := NewUserService(userRepository, newTtlRecordingCache(), dispatcher.dispatcher)

    account, found, findErr := userRepository.FindByUsername(exampleTestRuntime(), "user")
    if nil != findErr || false == found {
        t.Fatalf("expected the seeded account, got found=%v err=%v", found, findErr)
    }

    granted, outcome, grantErr := userService.GrantRole(runtimeInstance, account.Id, entity.RoleEditor)
    if nil != grantErr || repository.GrantRoleGranted != outcome || nil == granted {
        t.Fatalf("the grant answered %v, %d, %v", granted, outcome, grantErr)
    }

    if 1 != len(dispatcher.names()) || event.EventUserUpdated != dispatcher.names()[0] {
        t.Fatalf("the grant dispatched %v, wanted the one updated event", dispatcher.names())
    }

    if _, outcome, _ := userService.GrantRole(runtimeInstance, account.Id, entity.RoleEditor); repository.GrantRoleAlreadyHeld != outcome || 1 != len(dispatcher.names()) {
        t.Fatalf("a grant of a held role answered %d and dispatched %v, wanted already-held and no second event", outcome, dispatcher.names())
    }
}

type refusingOnceDispatcher struct {
    melodyeventcontract.EventDispatcher
    refused bool
}

func (instance *refusingOnceDispatcher) DispatchName(runtimeInstance melodycontainercontract.Runtime, eventName string, payload any) (melodyeventcontract.Event, error) {
    if false == instance.refused {
        instance.refused = true

        return nil, errors.New("redis: connection refused")
    }

    return instance.EventDispatcher.DispatchName(runtimeInstance, eventName, payload)
}

func TestUserService_GrantRoleHealsTheCacheWhenTheRoleIsAlreadyHeld(t *testing.T) {
    userRepository, repositoryErr := repository.NewUserRepository(persistence.NewCatalogStorage(nil).WithAccountSeed(), &persistence.CatalogSchema{})
    if nil != repositoryErr {
        t.Fatalf("unexpected repository error: %v", repositoryErr)
    }

    clockInstance := melodyclock.NewSystemClock()
    dispatcher := newRecordingDispatcher(clockInstance, event.EventUserUpdated)
    refusing := &refusingOnceDispatcher{EventDispatcher: dispatcher.dispatcher}

    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    t.Cleanup(func() { _ = containerInstance.CloseWithContext(context.Background()) })
    melodycontainer.MustRegister(
        containerInstance,
        melodylogging.ServiceLogger,
        func(resolver melodycontainercontract.Resolver) (melodyloggingcontract.Logger, error) {
            return melodylogging.NewNopLogger(), nil
        },
        melodycontainer.RegisterOptions{},
    )
    runtimeInstance := melodyruntime.NewRun(context.Background(), containerInstance.NewScope())

    cacheInstance := newTtlRecordingCache()
    userService := NewUserService(userRepository, cacheInstance, refusing)

    cached, found, _ := userService.FindByUsername(exampleTestRuntime(), "user")
    if false == found || 1 != len(cached.Roles) {
        t.Fatalf("expected the seeded account with one role, got %v", cached)
    }

    granted, outcome, grantErr := userService.GrantRole(runtimeInstance, cached.Id, entity.RoleEditor)
    if nil == grantErr || repository.GrantRoleGranted != outcome || nil == granted {
        t.Fatalf("expected the committed grant handed back beside its failed dispatch, got %v, %d, %v", granted, outcome, grantErr)
    }

    if dropped, _, _ := userService.FindByUsername(exampleTestRuntime(), "user"); 2 != len(dropped.Roles) {
        t.Fatalf("expected the committed grant to drop the account's entries despite the failed dispatch, got %v", dropped.Roles)
    }

    if _, outcome, grantErr := userService.GrantRole(runtimeInstance, cached.Id, entity.RoleEditor); nil != grantErr || repository.GrantRoleAlreadyHeld != outcome {
        t.Fatalf("expected the re-run to find the role held, got %d, %v", outcome, grantErr)
    }

    healed, _, _ := userService.FindByUsername(exampleTestRuntime(), "user")
    if 2 != len(healed.Roles) || entity.RoleEditor != healed.Roles[1] {
        t.Fatalf("expected the already-held answer to drop the stale entries so the directory is read again, got %v", healed.Roles)
    }
}

func TestUserService_GrantRoleAlreadyHeldDropsTheListEntryToo(t *testing.T) {
    userRepository, repositoryErr := repository.NewUserRepository(persistence.NewCatalogStorage(nil).WithAccountSeed(), &persistence.CatalogSchema{})
    if nil != repositoryErr {
        t.Fatalf("unexpected repository error: %v", repositoryErr)
    }

    clockInstance := melodyclock.NewSystemClock()
    dispatcher := newRecordingDispatcher(clockInstance, event.EventUserUpdated)

    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    t.Cleanup(func() { _ = containerInstance.CloseWithContext(context.Background()) })
    melodycontainer.MustRegister(
        containerInstance,
        melodylogging.ServiceLogger,
        func(resolver melodycontainercontract.Resolver) (melodyloggingcontract.Logger, error) {
            return melodylogging.NewNopLogger(), nil
        },
        melodycontainer.RegisterOptions{},
    )
    runtimeInstance := melodyruntime.NewRun(context.Background(), containerInstance.NewScope())

    cacheInstance := newTtlRecordingCache()
    userService := NewUserService(userRepository, cacheInstance, dispatcher.dispatcher)

    cached, found, _ := userService.FindByUsername(exampleTestRuntime(), "editor")
    if false == found || false == slices.Contains(cached.Roles, entity.RoleEditor) {
        t.Fatalf("expected the seeded editor holding its role, got %v", cached)
    }

    dropsBefore := len(cacheInstance.deletedKeyList())
    if _, outcome, grantErr := userService.GrantRole(runtimeInstance, cached.Id, entity.RoleEditor); nil != grantErr || repository.GrantRoleAlreadyHeld != outcome {
        t.Fatalf("expected the role found held, got %d, %v", outcome, grantErr)
    }

    dropped := cacheInstance.deletedKeyList()[dropsBefore:]
    for _, wanted := range []string{CacheKeyUserById(cached.Id), CacheKeyUserByUsername("editor"), CacheKeyUserList} {
        if false == slices.Contains(dropped, wanted) {
            t.Fatalf("expected the already-held answer to drop %q, it dropped %v", wanted, dropped)
        }
    }
}

func TestUserService_UpdateStoresACopyOfTheCallersRoleList(t *testing.T) {
    userRepository, repositoryErr := repository.NewUserRepository(persistence.NewCatalogStorage(nil).WithAccountSeed(), &persistence.CatalogSchema{})
    if nil != repositoryErr {
        t.Fatalf("unexpected repository error: %v", repositoryErr)
    }

    dispatcher := newRecordingDispatcher(melodyclock.NewSystemClock(), event.EventUserUpdated)

    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    t.Cleanup(func() { _ = containerInstance.CloseWithContext(context.Background()) })
    melodycontainer.MustRegister(
        containerInstance,
        melodylogging.ServiceLogger,
        func(resolver melodycontainercontract.Resolver) (melodyloggingcontract.Logger, error) {
            return melodylogging.NewNopLogger(), nil
        },
        melodycontainer.RegisterOptions{},
    )
    runtimeInstance := melodyruntime.NewRun(context.Background(), containerInstance.NewScope())

    userService := NewUserService(userRepository, newTtlRecordingCache(), dispatcher.dispatcher)

    target, found, findErr := userRepository.FindByUsername(exampleTestRuntime(), "editor")
    if nil != findErr || false == found {
        t.Fatalf("expected the seeded editor, got found=%v err=%v", found, findErr)
    }

    roles := []string{"ROLE_USER", "ROLE_EDITOR"}
    if _, updated, updateErr := userService.Update(runtimeInstance, target.Id, repository.UserChange{Roles: roles}, nil); nil != updateErr || false == updated {
        t.Fatalf("expected the update to land, got updated=%v err=%v", updated, updateErr)
    }

    roles[1] = "ROLE_ADMIN"

    stored, found, findErr := userRepository.FindById(exampleTestRuntime(), target.Id)
    if nil != findErr || false == found || "ROLE_EDITOR" != stored.Roles[1] {
        t.Fatalf("the caller's slice reached the stored account: %v", stored.Roles)
    }
}

type paddingUserRepository struct {
    repository.UserRepository
}

func (instance *paddingUserRepository) FindById(runtimeInstance melodycontainercontract.Runtime, id string) (*entity.User, bool, error) {
    return instance.UserRepository.FindById(runtimeInstance, strings.TrimRight(id, " "))
}

func TestFindByIdAnswersARowFoundForAnotherSpellingAsAbsentAndCachesNothing(t *testing.T) {
    inMemory, repositoryErr := repository.NewUserRepository(persistence.NewCatalogStorage(nil).WithAccountSeed(), &persistence.CatalogSchema{})
    if nil != repositoryErr {
        t.Fatalf("unexpected repository error: %v", repositoryErr)
    }

    editor, found, findErr := inMemory.FindByUsername(exampleTestRuntime(), "editor")
    if nil != findErr || false == found {
        t.Fatalf("expected the seeded editor, got found=%v err=%v", found, findErr)
    }

    cacheInstance := newTtlRecordingCache()
    userService := NewUserService(&paddingUserRepository{UserRepository: inMemory}, cacheInstance, nil)

    if _, padded, paddedErr := userService.FindById(exampleTestRuntime(), editor.Id + " "); nil != paddedErr || true == padded {
        t.Fatalf("expected the padded identifier answered absent, got found=%v err=%v", padded, paddedErr)
    }

    for _, write := range cacheInstance.writesFor(CacheKeyUserById(editor.Id + " ")) {
        if melodybound.Of(entityCacheTtl) == write.ttl {
            t.Fatalf("the account was cached under the padded identifier: %+v", write)
        }
    }

    if cached, exists, _ := melodycache.Get[*entity.UserProfile](melodycache.For(exampleTestRuntime(), cacheInstance), CacheKeyUserById(editor.Id + " ")); true == exists && nil != cached {
        t.Fatalf("the padded identifier holds an account in the cache: %+v", cached)
    }

    if _, canonical, canonicalErr := userService.FindById(exampleTestRuntime(), editor.Id); nil != canonicalErr || false == canonical {
        t.Fatalf("expected the canonical identifier found, got found=%v err=%v", canonical, canonicalErr)
    }

    if 0 == len(cacheInstance.writesFor(CacheKeyUserById(editor.Id))) {
        t.Fatalf("the canonical identifier was not cached")
    }
}

type slowUserRepository struct {
    repository.UserRepository
}

func (instance *slowUserRepository) All(runtimeInstance melodycontainercontract.Runtime) ([]*entity.User, error) {
    ctx := runtimeInstance.Context()

    return nil, waitForTheCallerContext(ctx)
}

func (instance *slowUserRepository) FindById(runtimeInstance melodycontainercontract.Runtime, id string) (*entity.User, bool, error) {
    ctx := runtimeInstance.Context()

    return nil, false, waitForTheCallerContext(ctx)
}

func (instance *slowUserRepository) FindByUsername(runtimeInstance melodycontainercontract.Runtime, username string) (*entity.User, bool, error) {
    ctx := runtimeInstance.Context()

    return nil, false, waitForTheCallerContext(ctx)
}

func TestUserService_TheReadDoorsEndOnTheCallersContext(t *testing.T) {
    userService := NewUserService(&slowUserRepository{}, newTtlRecordingCache(), nil)

    assertACanceledContextEndsTheRead(t, "List", func(ctx context.Context) error {
        _, listErr := userService.List(exampleTestRuntimeUnder(ctx))

        return listErr
    })
    assertACanceledContextEndsTheRead(t, "FindById", func(ctx context.Context) error {
        _, _, findErr := userService.FindById(exampleTestRuntimeUnder(ctx), "user-1")

        return findErr
    })
    assertACanceledContextEndsTheRead(t, "FindByUsername", func(ctx context.Context) error {
        _, _, findErr := userService.FindByUsername(exampleTestRuntimeUnder(ctx), "admin")

        return findErr
    })
}

func TestUserService_CreateDropsTheKeysWhenAListenerFailsAndAnswersTheCommittedAccount(t *testing.T) {
    underTest := newUserServiceUnderTest(t, refusingEveryDispatch, nil)
    keyList := []string{CacheKeyUserById("user-9"), CacheKeyUserByUsername("operator"), CacheKeyUserList}
    underTest.prime(t, keyList...)

    created, createErr := underTest.service.Create(underTest.runtime, "user-9", "operator", "operator@example.test", "digest", []string{entity.RoleUser})
    if nil != createErr || nil == created || "user-9" != created.Id {
        t.Fatalf("expected the committed account answered past the listener's failure, got %+v, %v", created, createErr)
    }

    underTest.assertDropped(t, keyList...)
}

func TestUserService_UpdateDropsTheOldAndTheNewNameWhenAListenerFailsAndAnswersTheCommittedAccount(t *testing.T) {
    underTest := newUserServiceUnderTest(t, refusingEveryDispatch, nil)
    keyList := []string{CacheKeyUserById("user-1"), CacheKeyUserByUsername("user"), CacheKeyUserByUsername("renamed"), CacheKeyUserList}
    underTest.prime(t, keyList...)

    renamed := "renamed"
    account, updated, updateErr := underTest.service.Update(underTest.runtime, "user-1", repository.UserChange{Username: &renamed}, nil)
    if nil != updateErr || false == updated || nil == account || "renamed" != account.Username {
        t.Fatalf("expected the committed rename answered past the listener's failure, got %+v, %t, %v", account, updated, updateErr)
    }

    underTest.assertDropped(t, keyList...)
}

func TestUserService_DeleteDropsTheKeysWhenAListenerFailsAndAnswersTheCommittedDelete(t *testing.T) {
    underTest := newUserServiceUnderTest(t, refusingEveryDispatch, nil)
    keyList := []string{CacheKeyUserById("user-1"), CacheKeyUserByUsername("user"), CacheKeyUserList}
    underTest.prime(t, keyList...)

    deleted, deleteErr := underTest.service.DeleteById(underTest.runtime, "user-1", nil)
    if nil != deleteErr || false == deleted {
        t.Fatalf("expected the committed delete answered past the listener's failure, got %t, %v", deleted, deleteErr)
    }

    underTest.assertDropped(t, keyList...)
}

func TestUserService_GrantRoleDropsTheKeysWhenAListenerFails(t *testing.T) {
    underTest := newUserServiceUnderTest(t, refusingEveryDispatch, nil)
    keyList := []string{CacheKeyUserById("user-1"), CacheKeyUserByUsername("user"), CacheKeyUserList}
    underTest.prime(t, keyList...)

    _, outcome, grantErr := underTest.service.GrantRole(underTest.runtime, "user-1", entity.RoleEditor)
    if nil == grantErr || repository.GrantRoleGranted != outcome {
        t.Fatalf("expected the committed grant answered with the listener's failure, got %d, %v", outcome, grantErr)
    }

    underTest.assertDropped(t, keyList...)
}

func TestUserService_DropAttemptsEveryKeyWhenOneDeleteFails(t *testing.T) {
    failing := &deleteFailingCache{failingKeyList: []string{CacheKeyUserById("user-1")}}
    underTest := newUserServiceUnderTest(t, nil, func(cacheInstance melodycachecontract.Cache) melodycachecontract.Cache {
        failing.Cache = cacheInstance

        return failing
    })

    dropErr := underTest.service.dropCachedAccount(exampleTestRuntime(), "user-1", "user", "renamed")
    if nil == dropErr {
        t.Fatal("expected the failed delete answered")
    }

    expected := []string{CacheKeyUserById("user-1"), CacheKeyUserList, CacheKeyUserByUsername("user"), CacheKeyUserByUsername("renamed")}
    if attempted := failing.attempted(); false == slices.Equal(expected, attempted) {
        t.Fatalf("expected every key attempted %v, got %v", expected, attempted)
    }
}

func TestUserService_CreateJournalsTheDropFailureWhenTheCacheIsDownAndAnswersTheCommittedAccount(t *testing.T) {
    underTest := newUserServiceUnderTest(t, nil, func(cacheInstance melodycachecontract.Cache) melodycachecontract.Cache {
        return &deleteFailingCache{Cache: cacheInstance}
    })

    created, createErr := underTest.service.Create(underTest.runtime, "user-9", "operator", "operator@example.test", "digest", []string{entity.RoleUser})
    if nil != createErr || nil == created {
        t.Fatalf("expected the committed account answered past the failed drop, got %+v, %v", created, createErr)
    }

    if records := underTest.logger.recorded(); 1 != len(records) || false == strings.Contains(fmt.Sprint(records[0]), "cache down") {
        t.Fatalf("expected the failed drop journaled at error, got %v", records)
    }

    if _, stored, _ := underTest.service.FindByUsernameInDirectory(exampleTestRuntime(), "operator"); false == stored {
        t.Fatal("expected the committed row stored")
    }
}

func TestUserService_CachedEntriesCarryNoPasswordDigest(t *testing.T) {
    underTest := newUserServiceUnderTest(t, nil, nil)

    stored, found, findErr := underTest.userRepository.FindByUsername(exampleTestRuntime(), "admin")
    if nil != findErr || false == found || "" == stored.Password {
        t.Fatalf("expected the seeded admin with a digest, got %v, %v", stored, findErr)
    }

    if _, listErr := underTest.service.List(exampleTestRuntime()); nil != listErr {
        t.Fatalf("list: %v", listErr)
    }

    profile, found, findErr := underTest.service.FindById(exampleTestRuntime(), stored.Id)
    if nil != findErr || false == found || "admin" != profile.Username {
        t.Fatalf("expected the admin by id, got %v, %v", profile, findErr)
    }

    if _, found, findErr := underTest.service.FindByUsername(exampleTestRuntime(), "admin"); nil != findErr || false == found {
        t.Fatalf("expected the admin by name, got %v", findErr)
    }

    payloadList := underTest.serializer.payloads()
    if 3 > len(payloadList) {
        t.Fatalf("expected the three doors to write their entries, got %d payloads", len(payloadList))
    }

    for _, payload := range payloadList {
        if true == strings.Contains(string(payload), stored.Password) {
            t.Fatalf("expected no cached payload to carry the password digest")
        }
    }
}

func TestUserService_TheTransactionalWritesHandTheRepositoryTheCallersActor(t *testing.T) {
    userRepository, userRepositoryErr := repository.NewUserRepository(persistence.NewCatalogStorage(nil).WithAccountSeed(), &persistence.CatalogSchema{})
    if nil != userRepositoryErr {
        t.Fatalf("build the user repository: %v", userRepositoryErr)
    }

    recording := &actorRecordingUserRepository{UserRepository: userRepository}
    userService := NewUserService(recording, newTtlRecordingCache(), melodyevent.NewEventDispatcher(melodyevent.EventDispatcherConfig{Clock: melodyclock.NewSystemClock()}))
    runtimeInstance := editorRuntime(t, "editor-7")

    renamed := "renamed-user"
    if _, _, updateErr := userService.Update(runtimeInstance, "user-1", repository.UserChange{Username: &renamed}, nil); nil != updateErr {
        t.Fatalf("update: %v", updateErr)
    }
    if _, _, grantErr := userService.GrantRole(runtimeInstance, "user-1", entity.RoleEditor); nil != grantErr {
        t.Fatalf("grant role: %v", grantErr)
    }
    if _, deleteErr := userService.DeleteById(runtimeInstance, "user-1", nil); nil != deleteErr {
        t.Fatalf("delete: %v", deleteErr)
    }

    if false == slices.Equal([]string{"editor-7", "editor-7", "editor-7"}, recording.actorList) {
        t.Fatalf("expected the three writes under the caller's actor, got %v", recording.actorList)
    }
}

func TestUserService_UpdateMarksThePasswordChangedOnlyWhenTheHashMoved(t *testing.T) {
    userRepository, repositoryErr := repository.NewUserRepository(persistence.NewCatalogStorage(nil).WithAccountSeed(), &persistence.CatalogSchema{})
    if nil != repositoryErr {
        t.Fatalf("unexpected repository error: %v", repositoryErr)
    }

    dispatcher := melodyevent.NewEventDispatcher(melodyevent.EventDispatcherConfig{Clock: melodyclock.NewSystemClock()})
    var marks []bool
    dispatcher.AddListener(
        event.EventUserUpdated,
        func(runtimeInstance melodycontainercontract.Runtime, eventValue melodyeventcontract.Event) error {
            marks = append(marks, eventValue.Payload().(*event.UserUpdatedEvent).PasswordChanged())

            return nil
        },
        melodyeventcontract.ListenerConfig{},
    )

    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    t.Cleanup(func() { _ = containerInstance.CloseWithContext(context.Background()) })
    melodycontainer.MustRegister(
        containerInstance,
        melodylogging.ServiceLogger,
        func(resolver melodycontainercontract.Resolver) (melodyloggingcontract.Logger, error) {
            return melodylogging.NewNopLogger(), nil
        },
        melodycontainer.RegisterOptions{},
    )
    runtimeInstance := melodyruntime.NewRun(context.Background(), containerInstance.NewScope())

    userService := NewUserService(userRepository, newTtlRecordingCache(), dispatcher)

    target, found, findErr := userRepository.FindByUsername(exampleTestRuntime(), "editor")
    if nil != findErr || false == found {
        t.Fatalf("expected the seeded editor, got found=%v err=%v", found, findErr)
    }

    newHash := "a-new-hash"
    for _, change := range []repository.UserChange{{Roles: []string{"ROLE_USER", "ROLE_EDITOR"}}, {PasswordHash: &newHash}} {
        if _, updated, updateErr := userService.Update(runtimeInstance, target.Id, change, nil); nil != updateErr || false == updated {
            t.Fatalf("expected the update to land, got updated=%v err=%v", updated, updateErr)
        }
    }

    if 2 != len(marks) || true == marks[0] || false == marks[1] {
        t.Fatalf("expected the role change unmarked and the password change marked, got %v", marks)
    }
}

func TestUserService_UpdateMarksTheRolesReducedOnlyWhenARoleWasTakenAway(t *testing.T) {
    userRepository, repositoryErr := repository.NewUserRepository(persistence.NewCatalogStorage(nil).WithAccountSeed(), &persistence.CatalogSchema{})
    if nil != repositoryErr {
        t.Fatalf("unexpected repository error: %v", repositoryErr)
    }

    dispatcher := melodyevent.NewEventDispatcher(melodyevent.EventDispatcherConfig{Clock: melodyclock.NewSystemClock()})
    var marks []bool
    dispatcher.AddListener(
        event.EventUserUpdated,
        func(runtimeInstance melodycontainercontract.Runtime, eventValue melodyeventcontract.Event) error {
            marks = append(marks, eventValue.Payload().(*event.UserUpdatedEvent).RolesReduced())

            return nil
        },
        melodyeventcontract.ListenerConfig{},
    )

    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    t.Cleanup(func() { _ = containerInstance.CloseWithContext(context.Background()) })
    melodycontainer.MustRegister(
        containerInstance,
        melodylogging.ServiceLogger,
        func(resolver melodycontainercontract.Resolver) (melodyloggingcontract.Logger, error) {
            return melodylogging.NewNopLogger(), nil
        },
        melodycontainer.RegisterOptions{},
    )
    runtimeInstance := melodyruntime.NewRun(context.Background(), containerInstance.NewScope())

    userService := NewUserService(userRepository, newTtlRecordingCache(), dispatcher)

    target, found, findErr := userRepository.FindByUsername(exampleTestRuntime(), "editor")
    if nil != findErr || false == found {
        t.Fatalf("expected the seeded editor, got found=%v err=%v", found, findErr)
    }

    newHash := "a-new-hash"
    for _, change := range []repository.UserChange{{Roles: []string{"ROLE_EDITOR", "ROLE_ADMIN"}}, {PasswordHash: &newHash}, {Roles: []string{"ROLE_ADMIN"}}, {Roles: []string{"ROLE_EDITOR"}}, {Roles: []string{"ROLE_USER"}}} {
        if _, updated, updateErr := userService.Update(runtimeInstance, target.Id, change, nil); nil != updateErr || false == updated {
            t.Fatalf("expected the update to land, got updated=%v err=%v", updated, updateErr)
        }
    }

    /* dropping ROLE_EDITOR beside ROLE_ADMIN keeps every grant the hierarchy expands; ROLE_ADMIN to ROLE_EDITOR takes one away */
    if 5 != len(marks) || true == marks[0] || true == marks[1] || true == marks[2] || false == marks[3] || false == marks[4] {
        t.Fatalf("expected a widening, a password change and a promotion unmarked and the demotions marked, got %v", marks)
    }
}
