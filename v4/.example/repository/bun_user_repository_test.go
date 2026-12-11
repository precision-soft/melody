package repository

import (
    "context"
    "database/sql/driver"
    "errors"
    "fmt"
    "strings"
    "testing"
    "time"

    melodybunorm "github.com/precision-soft/melody/integrations/bunorm/v4"
    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/migration"
    "github.com/precision-soft/melody/v4/.example/persistence"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/uptrace/bun"
)

func renderedUserByUsernameQuery(t *testing.T, wanted string) string {
    t.Helper()

    repositoryInstance := &bunUserRepository{database: newRenderingDatabase()}

    return userByUsernameQuery(repositoryInstance.database, &userRow{}, wanted).String()
}

func renderedUsernameTakenByAnotherQuery(t *testing.T, wanted string, excludedId string) string {
    t.Helper()

    return usernameTakenByAnotherQuery(newRenderingDatabase(), wanted, excludedId).String()
}

func TestUserByUsernameQuery_ComparesTheColumnTheApplicationFolded(t *testing.T) {
    rendered := renderedUserByUsernameQuery(t, "café")

    if false == strings.Contains(rendered, "username_normalized = 'café'") {
        t.Fatalf("expected the lookup to compare the folded column, got %q", rendered)
    }

    if true == strings.Contains(rendered, "LOWER(") {
        t.Fatalf("the lookup folds in the database again, where LOWER() and NormalizedUsername disagree: %q", rendered)
    }
}

func TestUsernameTakenByAnotherQuery_ComparesTheColumnTheApplicationFolded(t *testing.T) {
    rendered := renderedUsernameTakenByAnotherQuery(t, "café", "user-1")

    if false == strings.Contains(rendered, "username_normalized = 'café'") {
        t.Fatalf("expected the uniqueness door to compare the same column as the lookup; got %q", rendered)
    }

    if false == strings.Contains(rendered, "id != ") {
        t.Fatalf("expected the uniqueness door to exclude the account being updated, got %q", rendered)
    }
}

/* Go folds the Georgian Mtavruli capitals onto Mkhedruli and MySQL's LOWER() leaves them */
func TestNewUserRow_WritesTheNameAsNormalizedUsernameFoldsIt(t *testing.T) {
    row := newUserRow(entity.NewUser("user-1", "ᲐᲜᲐ", "", "hash", []string{entity.RoleUser}))

    if "ანა" != row.UsernameNormalized || NormalizedUsername("ანა") != row.UsernameNormalized {
        t.Fatalf("the folded column holds %q; wanted Go's folding, %q", row.UsernameNormalized, NormalizedUsername("ანა"))
    }

    if "ᲐᲜᲐ" != row.Username {
        t.Fatalf("the name as spelled was rewritten to %q", row.Username)
    }
}

func TestAsUsernameAlreadyExists_TranslatesOnlyTheUsernameIndexRefusal(t *testing.T) {
    driverRefusal := fmt.Errorf(
        "Error 1062 (23000): Duplicate entry 'zzprobe' for key 'melody_example_v4_user.%s'",
        migration.UserUsernameIndexName,
    )
    refusal := exception.NewError("audited insert failed", nil, driverRefusal)

    translated := asUsernameAlreadyExists(refusal)
    if nil == translated {
        t.Fatalf("expected the refusal to survive as an error")
    }

    if false == errors.Is(translated, ErrUsernameAlreadyExists) {
        t.Fatalf("expected the door's own refusal, got %q", translated.Error())
    }

    if "username already exists" != translated.Error() {
        t.Fatalf("expected the door's own message, got %q", translated.Error())
    }
}

func TestAsUsernameAlreadyExists_ReadsTheKeyClauseAtTheTailOfTheMessage(t *testing.T) {
    for _, value := range []string{
        "for key 'z'",
        "for key 'melody_example_v4_user.PRIMARY'",
    } {
        collision := exception.NewError(
            "audited update failed",
            nil,
            fmt.Errorf("Error 1062 (23000): Duplicate entry '%s' for key 'melody_example_v4_user.%s'", value, migration.UserUsernameIndexName),
        )

        if false == errors.Is(asUsernameAlreadyExists(collision), ErrUsernameAlreadyExists) {
            t.Fatalf("expected the collision on the username index to be read past the value %q, got %v", value, asUsernameAlreadyExists(collision))
        }
    }
}

func TestAsUsernameAlreadyExists_LeavesEveryOtherFailureAlone(t *testing.T) {
    primaryKey := exception.NewError(
        "audited insert failed",
        nil,
        fmt.Errorf("Error 1062 (23000): Duplicate entry 'user-7' for key 'melody_example_v4_user.PRIMARY'"),
    )

    if primaryKey != asUsernameAlreadyExists(primaryKey) {
        t.Fatalf("expected a duplicate identifier to stay the diagnosis it is, got %q", asUsernameAlreadyExists(primaryKey))
    }

    spelledLikeTheIndex := exception.NewError(
        "audited insert failed",
        nil,
        fmt.Errorf("Error 1062 (23000): Duplicate entry '%s' for key 'melody_example_v4_user.PRIMARY'", migration.UserUsernameIndexName),
    )

    if spelledLikeTheIndex != asUsernameAlreadyExists(spelledLikeTheIndex) {
        t.Fatalf("expected a duplicate identifier spelled like the index to stay the diagnosis it is, got %q", asUsernameAlreadyExists(spelledLikeTheIndex))
    }

    if nil != asUsernameAlreadyExists(nil) {
        t.Fatalf("expected a write that did not fail to stay unreported")
    }
}

type selfWrappingError struct {
    message string
}

func (instance *selfWrappingError) Error() string {
    return instance.message
}

func (instance *selfWrappingError) Unwrap() error {
    return instance
}

type selfJoiningError struct {
    message string
}

func (instance *selfJoiningError) Error() string {
    return instance.message
}

func (instance *selfJoiningError) Unwrap() []error {
    return []error{instance, instance}
}

func TestAsUsernameAlreadyExists_EndsOnAChainThatClosesOnItself(t *testing.T) {
    for _, writeErr := range []error{
        &selfWrappingError{message: "connection reset"},
        &selfJoiningError{message: "connection reset"},
    } {
        if translated := asUsernameAlreadyExists(writeErr); writeErr != translated {
            t.Errorf("a cyclic %T came back as %v, wanted it unchanged", writeErr, translated)
        }
    }

    driverRefusal := fmt.Errorf(
        "Error 1062 (23000): Duplicate entry 'zzprobe' for key 'melody_example_v4_user.%s'",
        migration.UserUsernameIndexName,
    )
    deep := exception.NewError("audited insert failed", nil, fmt.Errorf("tracked: %w", errors.Join(errors.New("other"), driverRefusal)))

    if translated := asUsernameAlreadyExists(deep); false == errors.Is(translated, ErrUsernameAlreadyExists) {
        t.Errorf("a refusal three links down came back as %v", translated)
    }
}

func lockedUserRows(id string, username string, password string, roles string) func(query string) ([]string, [][]driver.Value, error) {
    return func(query string) ([]string, [][]driver.Value, error) {
        if true == strings.Contains(query, "count(*)") {
            return []string{"count"}, [][]driver.Value{{int64(0)}}, nil
        }

        if true == strings.Contains(query, "FOR UPDATE") {
            return []string{"id", "username", "username_normalized", "email", "password", "roles"}, [][]driver.Value{{id, username, strings.ToLower(username), username + "@example.test", password, roles}}, nil
        }

        return []string{}, nil, nil
    }
}

func isUserUpdate(query string) bool {
    return true == strings.HasPrefix(query, "UPDATE") && true == strings.Contains(query, "melody_example_v4_user")
}

func TestBunUserRepositoryUpdate_WritesTheChangeOverTheRowItLockedAndNothingElse(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = lockedUserRows("user-7", "alice", "H2", "ROLE_USER")
    repositoryInstance := newBunUserRepository(persistence.NewCatalogStorage(database))

    renamed := "alice-renamed"
    before, after, updateErr := repositoryInstance.Update(exampleTestRuntime(), "user-7", UserChange{Username: &renamed}, nil)
    if nil != updateErr || nil == before {
        t.Fatalf("the update answered before=%v err=%v", before, updateErr)
    }

    if "H2" != after.Password || 1 != len(after.Roles) || entity.RoleUser != after.Roles[0] || renamed != after.Username {
        t.Fatalf("the update answered %+v; wanted the locked row's password and roles under the new name", after)
    }

    update := recorder.firstMatching(isUserUpdate)
    if false == strings.Contains(update, "'H2'") || false == strings.Contains(update, "'ROLE_USER'") || false == strings.Contains(update, "'"+renamed+"'") {
        t.Fatalf("the written row did not come from the locked read: %q", update)
    }

    queries := recorder.recordedQueries()
    lockAt, updateAt, commitAt := -1, -1, -1
    for index, query := range queries {
        switch {
        case true == strings.Contains(query, "FOR UPDATE") && -1 == lockAt:
            lockAt = index
        case true == isUserUpdate(query) && -1 == updateAt:
            updateAt = index
        case "COMMIT" == query:
            commitAt = index
        }
    }

    if false == (0 <= lockAt && lockAt < updateAt && updateAt < commitAt) {
        t.Fatalf("the read was not locked ahead of the write inside one transaction: %q", queries)
    }
}

func TestBunUserRepositoryUpdate_AGuardRefusalWritesNothing(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = lockedUserRows("admin-2", "admin-2", "H2", "ROLE_USER,ROLE_ADMIN")
    repositoryInstance := newBunUserRepository(persistence.NewCatalogStorage(database))

    refusal := errors.New("refused by the guard")
    var guarded *entity.User

    renamed := "taken-over"
    _, _, updateErr := repositoryInstance.Update(exampleTestRuntime(), "admin-2", UserChange{Username: &renamed}, func(current *entity.User) error {
        guarded = current

        return refusal
    })
    if false == errors.Is(updateErr, refusal) {
        t.Fatalf("the update answered %v; wanted the guard's refusal", updateErr)
    }

    if nil == guarded || false == holdsRole(guarded.Roles, entity.RoleAdmin) {
        t.Fatalf("the guard was not asked about the locked row, got %+v", guarded)
    }

    if 0 != recorder.countMatching(isUserUpdate) {
        t.Fatalf("a refused update still wrote: %q", recorder.recordedQueries())
    }
}

func TestBunUserRepositoryDeleteById_AGuardRefusalRemovesNothing(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = lockedUserRows("admin-2", "admin-2", "H2", "ROLE_USER,ROLE_ADMIN")
    repositoryInstance := newBunUserRepository(persistence.NewCatalogStorage(database))

    refusal := errors.New("refused by the guard")

    _, deleteErr := repositoryInstance.DeleteById(exampleTestRuntime(), "admin-2", func(current *entity.User) error {
        return refusal
    })
    if false == errors.Is(deleteErr, refusal) {
        t.Fatalf("the delete answered %v; wanted the guard's refusal", deleteErr)
    }

    isDelete := func(query string) bool {
        return true == strings.HasPrefix(query, "DELETE") && true == strings.Contains(query, "melody_example_v4_user")
    }
    if 0 != recorder.countMatching(isDelete) {
        t.Fatalf("a refused delete still removed: %q", recorder.recordedQueries())
    }

    recorder.queryHook = lockedUserRows("user-7", "alice", "H2", "ROLE_USER")
    removed, deleteErr := repositoryInstance.DeleteById(exampleTestRuntime(), "user-7", nil)
    if nil != deleteErr || nil == removed || "alice" != removed.Username {
        t.Fatalf("the admitted delete answered removed=%+v err=%v", removed, deleteErr)
    }

    if 1 != recorder.countMatching(isDelete) {
        t.Fatalf("the admitted delete issued %d deletes: %q", recorder.countMatching(isDelete), recorder.recordedQueries())
    }
}

func TestBunUserRepository_TheTransactionalWritesUnderAUnitOfWorkJoinItsTransaction(t *testing.T) {
    renamed := "alice-renamed"
    for name, write := range map[string]func(repositoryInstance *bunUserRepository, transactionRuntime melodycontainercontract.Runtime) error{
        "update": func(repositoryInstance *bunUserRepository, transactionRuntime melodycontainercontract.Runtime) error {
            _, _, updateErr := repositoryInstance.Update(transactionRuntime, "user-7", UserChange{Username: &renamed}, nil)

            return updateErr
        },
        "grant role": func(repositoryInstance *bunUserRepository, transactionRuntime melodycontainercontract.Runtime) error {
            _, _, grantErr := repositoryInstance.GrantRole(transactionRuntime, "user-7", entity.RoleEditor)

            return grantErr
        },
        "delete": func(repositoryInstance *bunUserRepository, transactionRuntime melodycontainercontract.Runtime) error {
            _, deleteErr := repositoryInstance.DeleteById(transactionRuntime, "user-7", nil)

            return deleteErr
        },
    } {
        t.Run(name, func(t *testing.T) {
            database, recorder := newFakeBunDatabase()
            recorder.queryHook = lockedUserRows("user-7", "alice", "H2", "ROLE_USER")
            repositoryInstance := newBunUserRepository(persistence.NewCatalogStorage(database))

            unitErr := melodybunorm.RunInTransaction(exampleTestRuntime(), database, melodybunorm.TransactionOptions{}, func(transactionRuntime melodycontainercontract.Runtime) error {
                return write(repositoryInstance, transactionRuntime)
            })
            if nil != unitErr {
                t.Fatalf("unit: %v", unitErr)
            }

            queries := recorder.recordedQueries()
            if 1 != countEqual(queries, "BEGIN") || 1 != countEqual(queries, "COMMIT") || 0 == countContaining(queries, "FOR UPDATE") {
                t.Fatalf("expected the locked read and the write inside the caller's one transaction, got %q", queries)
            }
        })
    }
}

func countContaining(queries []string, fragment string) int {
    count := 0
    for _, query := range queries {
        if true == strings.Contains(query, fragment) {
            count++
        }
    }

    return count
}

func TestBunUserRepository_TheTransactionalWritesOnAPoolOfOneRunInTheirUnitAndNameTheActor(t *testing.T) {
    renamed := "alice-renamed"
    for name, write := range map[string]func(repositoryInstance *bunUserRepository, runtimeInstance melodycontainercontract.Runtime) error{
        "update": func(repositoryInstance *bunUserRepository, runtimeInstance melodycontainercontract.Runtime) error {
            _, _, updateErr := repositoryInstance.Update(runtimeInstance, "user-7", UserChange{Username: &renamed}, nil)

            return updateErr
        },
        "grant role": func(repositoryInstance *bunUserRepository, runtimeInstance melodycontainercontract.Runtime) error {
            _, _, grantErr := repositoryInstance.GrantRole(runtimeInstance, "user-7", entity.RoleEditor)

            return grantErr
        },
        "delete": func(repositoryInstance *bunUserRepository, runtimeInstance melodycontainercontract.Runtime) error {
            _, deleteErr := repositoryInstance.DeleteById(runtimeInstance, "user-7", nil)

            return deleteErr
        },
    } {
        t.Run(name, func(t *testing.T) {
            runAloneAndJoined(
                t,
                func(recorder *queryRecorder) {
                    recorder.queryHook = lockedUserRows("user-7", "alice", "H2", "ROLE_USER")
                },
                func(database *bun.DB, runtimeInstance melodycontainercontract.Runtime) error {
                    return write(newBunUserRepository(persistence.NewCatalogStorage(database)), runtimeInstance)
                },
                func(t *testing.T, recorder *queryRecorder) {
                    assertAuditInsertsNameTheActor(t, recorder, 1)
                },
            )
        })
    }
}

func TestNewUserRow_StoresTheAddressTrimmedAndLowerCased(t *testing.T) {
    row := newUserRow(entity.NewUser("user-1", "ada", "  Ada.Lovelace@Example.TEST ", "hash", []string{entity.RoleUser}))

    if "ada.lovelace@example.test" != row.Email {
        t.Fatalf("expected the address stored as NormalizedEmail folds it, got %q", row.Email)
    }
}

func TestAsAccountKeyAlreadyExists_TranslatesTheEmailAndTheUsernameIndexRefusals(t *testing.T) {
    emailRefusal := fmt.Errorf("Error 1062 (23000): Duplicate entry 'ada@example.test' for key 'melody_example_v4_user.%s'", migration.UserEmailIndexName)
    if translated := asAccountKeyAlreadyExists(emailRefusal); false == errors.Is(translated, ErrEmailAlreadyExists) {
        t.Fatalf("expected the email index refusal answered as a taken address, got %v", translated)
    }

    usernameRefusal := fmt.Errorf("Error 1062 (23000): Duplicate entry 'ada' for key 'melody_example_v4_user.%s'", migration.UserUsernameIndexName)
    if translated := asAccountKeyAlreadyExists(usernameRefusal); false == errors.Is(translated, ErrUsernameAlreadyExists) {
        t.Fatalf("expected the username index refusal answered as a taken name, got %v", translated)
    }

    otherFailure := errors.New("connection reset")
    if translated := asAccountKeyAlreadyExists(otherFailure); otherFailure != translated {
        t.Fatalf("expected any other failure left alone, got %v", translated)
    }
}

const welcomeNoticeProbeStatement = "INSERT INTO welcome_notice_probe"

func welcomeNoticeRecording(recorded *[]string, writeErr error) persistence.AccountWelcomeNotice {
    return func(runtimeInstance melodycontainercontract.Runtime) (persistence.AccountWelcomeNoticeWriter, error) {
        return func(unitRuntime melodycontainercontract.Runtime, executor bun.IDB, userId string) error {
            if _, execErr := executor.ExecContext(unitRuntime.Context(), welcomeNoticeProbeStatement); nil != execErr {
                return execErr
            }

            *recorded = append(*recorded, userId)

            return writeErr
        }, nil
    }
}

func TestBunUserRepository_TheWelcomeNoticeIsWrittenInsideTheCreationsUnitAfterTheAccountsRow(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = countingRows(0)

    recorded := []string{}
    repositoryInstance := newBunUserRepository(persistence.NewCatalogStorage(database).WithAccountWelcomeNotice(welcomeNoticeRecording(&recorded, nil)))

    if createErr := repositoryInstance.Create(exampleTestRuntime(), entity.NewUser("user-77", "ada", " Ada@Example.Test ", "digest", []string{entity.RoleUser})); nil != createErr {
        t.Fatalf("expected the account created, got %v", createErr)
    }

    if 1 != len(recorded) || "user-77" != recorded[0] {
        t.Fatalf("expected one notice naming the account, got %+v", recorded)
    }

    queries := recorder.recordedQueries()
    begin := indexOfEqual(queries, "BEGIN")
    insert := indexOfPrefix(queries, "INSERT INTO `melody_example_v4_user`")
    notice := indexOfEqual(queries, welcomeNoticeProbeStatement)
    commit := indexOfEqual(queries, "COMMIT")
    if 1 != countEqual(queries, "BEGIN") || false == (begin < insert && insert < notice && notice < commit) {
        t.Fatalf("expected the account's row then its notice inside one unit, got %q", queries)
    }
}

func TestBunUserRepository_ANoticeThatFailsRollsTheCreationBack(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = countingRows(0)

    noticeErr := errors.New("the outbox refused the notice")
    recorded := []string{}
    repositoryInstance := newBunUserRepository(persistence.NewCatalogStorage(database).WithAccountWelcomeNotice(welcomeNoticeRecording(&recorded, noticeErr)))

    createErr := repositoryInstance.Create(exampleTestRuntime(), entity.NewUser("user-77", "ada", "ada@example.test", "digest", []string{entity.RoleUser}))
    if false == errors.Is(createErr, noticeErr) {
        t.Fatalf("expected the notice's failure answered, got %v", createErr)
    }

    queries := recorder.recordedQueries()
    if 1 != countEqual(queries, "ROLLBACK") || 0 != countEqual(queries, "COMMIT") || -1 == indexOfPrefix(queries, "INSERT INTO `melody_example_v4_user`") {
        t.Fatalf("expected the inserted account rolled back with its unit, got %q", queries)
    }
}

func TestBunUserRepository_ANoticeThatCannotBePreparedOpensNoUnit(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = countingRows(0)

    prepareErr := errors.New("the outbox store does not resolve")
    repositoryInstance := newBunUserRepository(persistence.NewCatalogStorage(database).WithAccountWelcomeNotice(func(runtimeInstance melodycontainercontract.Runtime) (persistence.AccountWelcomeNoticeWriter, error) {
        return nil, prepareErr
    }))

    createErr := repositoryInstance.Create(exampleTestRuntime(), entity.NewUser("user-77", "ada", "ada@example.test", "digest", []string{entity.RoleUser}))
    if false == errors.Is(createErr, prepareErr) || 0 != len(recorder.recordedQueries()) {
        t.Fatalf("expected the refusal answered before any statement, got %v and %q", createErr, recorder.recordedQueries())
    }
}

func TestBunUserRepository_ATakenAddressIsRefusedInAnySpellingBeforeTheInsert(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = countingRows(1)

    createErr := newBunUserRepository(persistence.NewCatalogStorage(database)).Create(exampleTestRuntime(), entity.NewUser("user-77", "ada", "ADA@example.test", "digest", []string{entity.RoleUser}))
    if false == errors.Is(createErr, ErrEmailAlreadyExists) {
        t.Fatalf("expected the taken address refused, got %v", createErr)
    }

    queries := recorder.recordedQueries()
    countQuery := indexOfPrefix(queries, "SELECT count(*)")
    if -1 == countQuery || false == strings.Contains(queries[countQuery], "email = 'ada@example.test'") || -1 != indexOfPrefix(queries, "INSERT INTO `melody_example_v4_user`") {
        t.Fatalf("expected the lower-cased address looked up and nothing inserted, got %q", queries)
    }
}

func TestBunUserRepository_AnAccountWithoutAnAddressIsRefusedBeforeAnyStatement(t *testing.T) {
    database, recorder := newFakeBunDatabase()

    createErr := newBunUserRepository(persistence.NewCatalogStorage(database)).Create(exampleTestRuntime(), entity.NewUser("user-77", "ada", "  ", "digest", []string{entity.RoleUser}))
    if nil == createErr || "email is required" != createErr.Error() || 0 != len(recorder.recordedQueries()) {
        t.Fatalf("expected the address required before any statement, got %v and %q", createErr, recorder.recordedQueries())
    }
}

func TestEmailTakenByAnother_LooksTheAddressUpAmongTheOtherAccountsOnly(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = countingRows(0)

    taken, takenErr := emailTakenByAnother(t.Context(), database, " Ada@Example.Test", "user-1")
    if nil != takenErr || true == taken {
        t.Fatalf("expected the address free, got %v and %v", taken, takenErr)
    }

    queries := recorder.recordedQueries()
    if 1 != len(queries) || false == strings.Contains(queries[0], "email = 'ada@example.test'") || false == strings.Contains(queries[0], "id != 'user-1'") {
        t.Fatalf("expected one lookup of the lower-cased address excluding the account itself, got %q", queries)
    }
}

func indexOfPrefix(queries []string, prefix string) int {
    for index, query := range queries {
        if true == strings.HasPrefix(query, prefix) {
            return index
        }
    }

    return -1
}

func TestBunUserRepositoryDeletedAccountRecorded_ReadsTheAuditTrailsDeletionOfTheAccount(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    repositoryInstance := newBunUserRepository(persistence.NewCatalogStorage(database))

    if deleted, deletedErr := repositoryInstance.DeletedAccountRecorded(exampleTestRuntime(), " "); nil != deletedErr || true == deleted || 0 != len(recorder.recordedQueries()) {
        t.Fatalf("expected an empty identifier answered without a query, got %v %v %q", deleted, deletedErr, recorder.recordedQueries())
    }

    _, _ = repositoryInstance.DeletedAccountRecorded(exampleTestRuntime(), "user-7")

    readsTheDeletion := func(query string) bool {
        return true == strings.Contains(query, "DISTINCT entity_id") && true == strings.Contains(query, persistence.AuditTable) &&
            true == strings.Contains(query, "'"+persistence.AuditEntityUser+"'") && true == strings.Contains(query, "'user-7'") && true == strings.Contains(query, "'DELETE'")
    }
    if 1 != recorder.countMatching(readsTheDeletion) {
        t.Fatalf("expected one read of the account's deletion in the audit trail, got %q", recorder.recordedQueries())
    }
}

func TestBunUserRepository_FindsAndRecordsADeletedAccountOnlyUnderItsExactSpellingOnMySql(t *testing.T) {
    database := openLiveCatalogDatabase(t)
    runtimeInstance := actorRuntimeWithDeadline(t)
    probeSuffix := time.Now().UnixNano()
    repositoryInstance := newBunUserRepository(persistence.NewCatalogStorage(database))

    user := entity.NewUser("", fmt.Sprintf("exact-spelling-%d", probeSuffix), fmt.Sprintf("exact-spelling-%d@example.test", probeSuffix), "digest", []string{entity.RoleUser})
    createErr := repositoryInstance.Create(runtimeInstance, user)
    if "" != user.Id {
        t.Cleanup(func() {
            _, _ = database.NewDelete().Model((*userRow)(nil)).Where("id = ?", user.Id).Exec(context.Background())
            _, _ = database.NewDelete().Table(persistence.AuditTable).Where("entity = ?", persistence.AuditEntityUser).Where("entity_id = ?", user.Id).Exec(context.Background())
        })
    }
    if nil != createErr {
        t.Fatalf("create the probe account: %v", createErr)
    }

    if _, found, findErr := repositoryInstance.FindById(runtimeInstance, user.Id+" "); nil != findErr || true == found {
        t.Fatalf("expected the padded spelling to name no account, got found=%v err=%v", found, findErr)
    }

    if account, found, findErr := repositoryInstance.FindById(runtimeInstance, user.Id); nil != findErr || false == found || user.Id != account.Id {
        t.Fatalf("expected the exact spelling to find the account, got %+v found=%v err=%v", account, found, findErr)
    }

    if removed, deleteErr := repositoryInstance.DeleteById(runtimeInstance, user.Id, nil); nil != deleteErr || nil == removed {
        t.Fatalf("delete the probe account: %v %v", removed, deleteErr)
    }

    for _, spelling := range []string{user.Id + " ", " " + user.Id, strings.ToUpper(user.Id)} {
        if deleted, deletedErr := repositoryInstance.DeletedAccountRecorded(runtimeInstance, spelling); nil != deletedErr || true == deleted {
            t.Fatalf("expected %q to name no deleted account, got %v err=%v", spelling, deleted, deletedErr)
        }
    }

    if deleted, deletedErr := repositoryInstance.DeletedAccountRecorded(runtimeInstance, user.Id); nil != deletedErr || false == deleted {
        t.Fatalf("expected the exact spelling recorded as deleted, got %v err=%v", deleted, deletedErr)
    }
}

func TestBunUserRepositoryUpdate_ASaveOfTheSameValuesLeavesNoAuditEntry(t *testing.T) {
    database, recorder := newFakeBunDatabase()
    recorder.queryHook = lockedUserRows("user-7", "alice", "H2", "ROLE_USER")

    same := "alice"
    if before, _, updateErr := newBunUserRepository(persistence.NewCatalogStorage(database)).Update(exampleTestRuntime(), "user-7", UserChange{Username: &same}, nil); nil != updateErr || nil == before {
        t.Fatalf("expected the unchanged save answered, got before=%v err=%v", before, updateErr)
    }

    if audits := countAuditInserts(recorder); 0 != audits {
        t.Fatalf("expected the unchanged save to file no audit entry, got %d", audits)
    }

    database, recorder = newFakeBunDatabase()
    recorder.queryHook = lockedUserRows("user-7", "alice", "H2", "ROLE_USER")

    renamed := "alice-renamed"
    if _, _, updateErr := newBunUserRepository(persistence.NewCatalogStorage(database)).Update(exampleTestRuntime(), "user-7", UserChange{Username: &renamed}, nil); nil != updateErr {
        t.Fatalf("the rename failed: %v", updateErr)
    }

    if audits := countAuditInserts(recorder); 1 != audits {
        t.Fatalf("expected the rename to file one audit entry, got %d", audits)
    }
}

func countAuditInserts(recorder *queryRecorder) int {
    count := 0
    for _, query := range recorder.recordedQueries() {
        if true == isAuditInsert(query) {
            count++
        }
    }

    return count
}
