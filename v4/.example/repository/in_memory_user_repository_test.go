package repository

import (
    "errors"
    "sync"
    "testing"

    "github.com/precision-soft/melody/v4/.example/entity"
)

func TestInMemoryUserRepositoryConcurrentReadAndDelete(t *testing.T) {
    runtimeInstance := exampleTestRuntime()
    repositoryInstance := newInMemoryUserRepository(true)

    waitGroup := sync.WaitGroup{}
    waitGroup.Add(2)

    go func() {
        defer waitGroup.Done()

        for round := 0; round < concurrentRounds; round++ {
            users, allErr := repositoryInstance.All(runtimeInstance)
            if nil != allErr {
                t.Errorf("all: %v", allErr)
                return
            }

            for _, user := range users {
                if nil == user {
                    continue
                }

                _ = user.Id
            }
        }
    }()

    go func() {
        defer waitGroup.Done()

        for round := 0; round < concurrentRounds; round++ {
            createErr := repositoryInstance.Create(runtimeInstance, entity.NewUser("user-first", "first", "first@example.test", "hash", []string{entity.RoleUser}))
            if nil != createErr {
                t.Errorf("create first: %v", createErr)
                return
            }

            createErr = repositoryInstance.Create(runtimeInstance, entity.NewUser("user-second", "second", "second@example.test", "hash", []string{entity.RoleUser}))
            if nil != createErr {
                t.Errorf("create second: %v", createErr)
                return
            }

            _, deleteErr := repositoryInstance.DeleteById(exampleTestRuntime(), "user-first", nil)
            if nil != deleteErr {
                t.Errorf("delete first: %v", deleteErr)
                return
            }

            _, deleteErr = repositoryInstance.DeleteById(exampleTestRuntime(), "user-second", nil)
            if nil != deleteErr {
                t.Errorf("delete second: %v", deleteErr)
                return
            }
        }
    }()

    waitGroup.Wait()

    users, allErr := repositoryInstance.All(runtimeInstance)
    if nil != allErr {
        t.Fatalf("all: %v", allErr)
    }

    if 3 != len(users) {
        t.Fatalf("expected the seeded users to survive, got %d", len(users))
    }
}

func TestInMemoryUserRepositoryFindByUsernameIgnoresCase(t *testing.T) {
    runtimeInstance := exampleTestRuntime()
    repositoryInstance := newInMemoryUserRepository(true)

    user, found, findErr := repositoryInstance.FindByUsername(runtimeInstance, "  ADMIN ")
    if nil != findErr {
        t.Fatalf("find by username: %v", findErr)
    }

    if false == found {
        t.Fatalf("expected the seeded admin to be found whatever the case")
    }

    if "admin" != user.Username {
        t.Fatalf("expected the seeded admin, got %q", user.Username)
    }
}

func TestInMemoryUserRepositoryRefusesAnIdentifierThatIsAlreadyTaken(t *testing.T) {
    runtimeInstance := exampleTestRuntime()
    repositoryInstance := newInMemoryUserRepository(true)

    first := entity.NewUser("user-90", "zz-first", "zz-first@example.test", "digest", []string{entity.RoleUser})
    if createErr := repositoryInstance.Create(runtimeInstance, first); nil != createErr {
        t.Fatalf("expected a free identifier to be accepted, got %v", createErr)
    }

    createErr := repositoryInstance.Create(runtimeInstance, entity.NewUser("user-90", "zz-second", "zz-second@example.test", "digest", []string{entity.RoleUser}))
    if nil == createErr {
        t.Fatalf("expected the occupied identifier to be refused")
    }

    if "id already exists" != createErr.Error() {
        t.Fatalf("expected the refusal the sibling repositories answer, got %q", createErr.Error())
    }

    all, allErr := repositoryInstance.All(runtimeInstance)
    if nil != allErr {
        t.Fatalf("all: %v", allErr)
    }

    carrying := 0
    for _, user := range all {
        if "user-90" == user.Id {
            carrying++
        }
    }

    if 1 != carrying {
        t.Fatalf("expected one row to carry the identifier, found %d", carrying)
    }

    found, exists, findErr := repositoryInstance.FindById(runtimeInstance, "user-90")
    if nil != findErr {
        t.Fatalf("find by id: %v", findErr)
    }

    if false == exists || "zz-first" != found.Username {
        t.Fatalf("expected the identifier to still name the account that took it, got exists=%t user=%v", exists, found)
    }
}

func TestInMemoryUserRepositoryGrantRoleAppendsOnceOntoACopy(t *testing.T) {
    runtimeInstance := exampleTestRuntime()
    repositoryInstance := newInMemoryUserRepository(true)

    before, _, _ := repositoryInstance.FindByUsername(runtimeInstance, "user")

    granted, outcome, grantErr := repositoryInstance.GrantRole(exampleTestRuntime(), before.Id, entity.RoleEditor)
    if nil != grantErr || GrantRoleGranted != outcome {
        t.Fatalf("the grant answered %d, %v; wanted GrantRoleGranted", outcome, grantErr)
    }

    if 1 != len(before.Roles) {
        t.Fatalf("the value read before the grant now holds %v: the roles were appended in place", before.Roles)
    }

    if nil == granted || 2 != len(granted.Roles) || entity.RoleEditor != granted.Roles[1] {
        t.Fatalf("the grant handed back %v, wanted the widened account", granted)
    }
    granted.Roles[0] = "mutated"
    if stored, _, _ := repositoryInstance.FindById(runtimeInstance, before.Id); "mutated" == stored.Roles[0] {
        t.Fatal("the account handed back is the stored value")
    }

    _, outcome, grantErr = repositoryInstance.GrantRole(exampleTestRuntime(), before.Id, entity.RoleEditor)
    if nil != grantErr || GrantRoleAlreadyHeld != outcome {
        t.Fatalf("a second grant answered %d, %v; wanted GrantRoleAlreadyHeld", outcome, grantErr)
    }

    after, _, _ := repositoryInstance.FindById(runtimeInstance, before.Id)
    if 2 != len(after.Roles) || entity.RoleEditor != after.Roles[1] {
        t.Fatalf("two grants of one role stored %v, wanted it once", after.Roles)
    }

    _, outcome, grantErr = repositoryInstance.GrantRole(exampleTestRuntime(), "user-none", entity.RoleEditor)
    if nil != grantErr || GrantRoleAccountAbsent != outcome {
        t.Fatalf("a grant on a missing account answered %d, %v; wanted GrantRoleAccountAbsent", outcome, grantErr)
    }
}

func TestInMemoryUserRepositoryCreate_NeverMintsADeletedSeededIdentifier(t *testing.T) {
    runtimeInstance := exampleTestRuntime()
    repositoryInstance := newInMemoryUserRepository(true)

    if _, deleteErr := repositoryInstance.DeleteById(exampleTestRuntime(), "user-3", nil); nil != deleteErr {
        t.Fatalf("delete: %v", deleteErr)
    }

    user := entity.NewUser("", "probe", "probe@example.test", "hash", []string{entity.RoleUser})
    if createErr := repositoryInstance.Create(runtimeInstance, user); nil != createErr {
        t.Fatalf("create: %v", createErr)
    }

    if "user-4" != user.Id {
        t.Fatalf("expected user-4 after the seeded user-3 was deleted, got %q", user.Id)
    }
}

func TestInMemoryUserRepository_StoresTheAddressLowerCasedAndRefusesItInAnyOtherSpelling(t *testing.T) {
    repositoryInstance := newInMemoryUserRepository(true)
    runtimeInstance := exampleTestRuntime()

    created := entity.NewUser("", "ada", " Ada@Example.Test ", "digest", []string{entity.RoleUser})
    if createErr := repositoryInstance.Create(runtimeInstance, created); nil != createErr {
        t.Fatalf("create: %v", createErr)
    }
    if "ada@example.test" != created.Email {
        t.Fatalf("expected the address stored lower-cased, got %q", created.Email)
    }

    if createErr := repositoryInstance.Create(runtimeInstance, entity.NewUser("", "grace", "ADA@example.test", "digest", []string{entity.RoleUser})); false == errors.Is(createErr, ErrEmailAlreadyExists) {
        t.Fatalf("expected the address taken in another spelling refused, got %v", createErr)
    }

    if createErr := repositoryInstance.Create(runtimeInstance, entity.NewUser("", "grace", "EDITOR@example.test", "digest", []string{entity.RoleUser})); false == errors.Is(createErr, ErrEmailAlreadyExists) {
        t.Fatalf("expected a seeded address refused, got %v", createErr)
    }

    taken := "Ada@example.test"
    if _, _, updateErr := repositoryInstance.Update(runtimeInstance, "user-1", UserChange{Email: &taken}, nil); false == errors.Is(updateErr, ErrEmailAlreadyExists) {
        t.Fatalf("expected an update onto a taken address refused, got %v", updateErr)
    }

    own := "ADA@example.test"
    if _, after, updateErr := repositoryInstance.Update(runtimeInstance, created.Id, UserChange{Email: &own}, nil); nil != updateErr || "ada@example.test" != after.Email {
        t.Fatalf("expected an account to keep its own address in another spelling, got %+v and %v", after, updateErr)
    }
}

func TestInMemoryUserRepositoryDeletedAccountRecorded_AnswersADeletedAccountOnly(t *testing.T) {
    repositoryInstance := newInMemoryUserRepository(true)

    if deleted, deletedErr := repositoryInstance.DeletedAccountRecorded(exampleTestRuntime(), "user-2"); nil != deletedErr || true == deleted {
        t.Fatalf("expected a live account not answered deleted, got %v %v", deleted, deletedErr)
    }

    if _, deleteErr := repositoryInstance.DeleteById(exampleTestRuntime(), "user-2", nil); nil != deleteErr {
        t.Fatalf("delete: %v", deleteErr)
    }

    if deleted, deletedErr := repositoryInstance.DeletedAccountRecorded(exampleTestRuntime(), "user-2"); nil != deletedErr || false == deleted {
        t.Fatalf("expected the deleted account answered deleted, got %v %v", deleted, deletedErr)
    }

    if deleted, deletedErr := repositoryInstance.DeletedAccountRecorded(exampleTestRuntime(), "user-99"); nil != deletedErr || true == deleted {
        t.Fatalf("expected an identifier no account held not answered deleted, got %v %v", deleted, deletedErr)
    }

    if deleted, deletedErr := repositoryInstance.DeletedAccountRecorded(exampleTestRuntime(), "user-2 "); nil != deletedErr || true == deleted {
        t.Fatalf("expected another spelling of the deleted account not answered deleted, got %v %v", deleted, deletedErr)
    }
}
