package repository

import (
    "context"
    "database/sql"
    "errors"
    "fmt"
    "slices"
    "strings"

    melodybunorm "github.com/precision-soft/melody/integrations/bunorm/v4"
    melodyaudit "github.com/precision-soft/melody/integrations/bunorm/v4/audit"
    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/migration"
    "github.com/precision-soft/melody/v4/.example/persistence"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/uptrace/bun"
)

type userRow struct {
    bun.BaseModel `bun:"table:melody_example_v4_user,alias:example_user"`

    Id                 string `bun:"id,pk"`
    Username           string `bun:"username,notnull"`
    UsernameNormalized string `bun:"username_normalized,notnull"`
    Email              string `bun:"email,notnull"`
    Password           string `bun:"password,notnull" audit:"redact"`
    Roles              string `bun:"roles,notnull"`
}

func newUserRow(user *entity.User) *userRow {
    return &userRow{
        Id:                 user.Id,
        Username:           user.Username,
        UsernameNormalized: NormalizedUsername(user.Username),
        Email:              NormalizedEmail(user.Email),
        Password:           user.Password,
        Roles:              strings.Join(user.Roles, ","),
    }
}

func (instance *userRow) toEntity() *entity.User {
    roles := make([]string, 0)

    for _, role := range strings.Split(instance.Roles, ",") {
        trimmedRole := strings.TrimSpace(role)
        if "" == trimmedRole {
            continue
        }

        roles = append(roles, trimmedRole)
    }

    return entity.NewUser(instance.Id, instance.Username, instance.Email, instance.Password, roles)
}

func newBunUserRepository(storage *persistence.CatalogStorage) *bunUserRepository {
    return &bunUserRepository{database: storage.Database(), tracker: storage.Tracker(), recorder: storage.Recorder(), seedsAccounts: storage.SeedsAccounts(), welcomeNotice: storage.AccountWelcomeNotice(), markOutage: storage.MarkOutage}
}

const userIdentifierMintLockName = "melody_example_v4_user.id"

type bunUserRepository struct {
    database      *bun.DB
    tracker       *melodyaudit.Tracker
    recorder      *melodyaudit.Recorder
    seedsAccounts bool
    welcomeNotice persistence.AccountWelcomeNotice
    markOutage    outageMarking
}

func (instance *bunUserRepository) seedIfEmpty(runtimeInstance melodycontainercontract.Runtime) error {
    if false == instance.seedsAccounts {
        return nil
    }

    identifierList := make([]string, 0)
    for _, user := range seedUserList() {
        identifierList = append(identifierList, user.Id)
    }

    return seedIfEmptyAudited(runtimeInstance, instance.database, instance.recorder, persistence.AuditEntityUser, "user-", identifierList, func() []*userRow {
        seedList := seedUserList()
        rowList := make([]*userRow, 0, len(seedList))
        for _, user := range seedList {
            rowList = append(rowList, newUserRow(user))
        }

        return rowList
    }, func(row *userRow) string {
        return row.Id
    })
}

func (instance *bunUserRepository) All(runtimeInstance melodycontainercontract.Runtime) (_ []*entity.User, resultErr error) {
    defer instance.markOutage.of(&resultErr)

    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.bunUserRepository.All"); nil != refuseErr {
        return nil, refuseErr
    }

    executor := melodybunorm.Executor(runtimeInstance, instance.database)
    ctx := runtimeInstance.Context()

    rowList := make([]*userRow, 0)

    selectErr := executor.
        NewSelect().
        Model(&rowList).
        Order("id ASC").
        Scan(ctx)
    if nil != selectErr {
        return nil, selectErr
    }

    users := make([]*entity.User, 0, len(rowList))
    for _, row := range rowList {
        users = append(users, row.toEntity())
    }

    return users, nil
}

func (instance *bunUserRepository) FindById(runtimeInstance melodycontainercontract.Runtime, id string) (_ *entity.User, _ bool, resultErr error) {
    defer instance.markOutage.of(&resultErr)

    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.bunUserRepository.FindById"); nil != refuseErr {
        return nil, false, refuseErr
    }

    row, found, findErr := instance.findRowById(runtimeInstance, id)
    if nil != findErr {
        return nil, false, findErr
    }

    /* utf8mb4_bin pads trailing spaces, so "user-2 " would find user-2: an identifier is the account's only when it is spelled exactly */
    if false == found || id != row.Id {
        return nil, false, nil
    }

    return row.toEntity(), true, nil
}

func (instance *bunUserRepository) FindByUsername(runtimeInstance melodycontainercontract.Runtime, username string) (_ *entity.User, _ bool, resultErr error) {
    defer instance.markOutage.of(&resultErr)

    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.bunUserRepository.FindByUsername"); nil != refuseErr {
        return nil, false, refuseErr
    }

    ctx := runtimeInstance.Context()

    wanted := NormalizedUsername(username)
    if "" == wanted {
        return nil, false, nil
    }

    row := &userRow{}

    selectErr := userByUsernameQuery(melodybunorm.Executor(runtimeInstance, instance.database), row, wanted).Scan(ctx)
    if nil != selectErr {
        if true == errors.Is(selectErr, sql.ErrNoRows) {
            return nil, false, nil
        }

        return nil, false, selectErr
    }

    return row.toEntity(), true, nil
}

func (instance *bunUserRepository) findRowById(runtimeInstance melodycontainercontract.Runtime, id string) (*userRow, bool, error) {
    executor := melodybunorm.Executor(runtimeInstance, instance.database)
    ctx := runtimeInstance.Context()

    row := &userRow{}

    selectErr := executor.
        NewSelect().
        Model(row).
        Where("id = ?", id).
        Limit(1).
        Scan(ctx)
    if nil != selectErr {
        if true == errors.Is(selectErr, sql.ErrNoRows) {
            return nil, false, nil
        }

        return nil, false, selectErr
    }

    return row, true, nil
}

func (instance *bunUserRepository) Create(runtimeInstance melodycontainercontract.Runtime, user *entity.User) (resultErr error) {
    defer instance.markOutage.of(&resultErr)

    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.bunUserRepository.Create"); nil != refuseErr {
        return refuseErr
    }

    validationErr := validateUser(user)
    if nil != validationErr {
        return validationErr
    }

    user.Email = NormalizedEmail(user.Email)

    if nil == instance.welcomeNotice {
        return instance.create(runtimeInstance, user, nil)
    }

    noticeWriter, prepareErr := instance.welcomeNotice(runtimeInstance)
    if nil != prepareErr {
        return prepareErr
    }

    return melodybunorm.RunInTransaction(auditRuntime(runtimeInstance), instance.database, melodybunorm.TransactionOptions{}, func(transactionRuntime melodycontainercontract.Runtime) error {
        return instance.create(transactionRuntime, user, noticeWriter)
    })
}

func (instance *bunUserRepository) create(runtimeInstance melodycontainercontract.Runtime, user *entity.User, noticeWriter persistence.AccountWelcomeNoticeWriter) error {
    ctx := runtimeInstance.Context()

    _, usernameExists, usernameErr := instance.FindByUsername(runtimeInstance, user.Username)
    if nil != usernameErr {
        return usernameErr
    }

    if true == usernameExists {
        return ErrUsernameAlreadyExists
    }

    emailTaken, emailErr := emailTakenByAnother(ctx, melodybunorm.Executor(runtimeInstance, instance.database), user.Email, "")
    if nil != emailErr {
        return emailErr
    }

    if true == emailTaken {
        return ErrEmailAlreadyExists
    }

    mintsIdentifier := "" == strings.TrimSpace(user.Id)
    if false == mintsIdentifier {
        if ceilingErr := refuseIdentifierAtCeiling(user.Id, "user-"); nil != ceilingErr {
            return ceilingErr
        }

        _, occupied, occupiedErr := instance.findRowById(runtimeInstance, user.Id)
        if nil != occupiedErr {
            return occupiedErr
        }

        if true == occupied {
            return ErrIdAlreadyExists
        }
    }

    insertErr := insertWithMintedIdentifier(
        runtimeInstance,
        instance.database,
        userIdentifierMintLockName,
        identifierSequence{prefix: "user-", identifier: func() string { return user.Id }},
        mintsIdentifier,
        func(executor bun.IDB, floor string) error {
            identifierList, identifierErr := identifierListOf[userRow](ctx, executor)
            if nil != identifierErr {
                return identifierErr
            }

            user.Id = nextUserId(append(identifierList, floor))

            return nil
        },
        func(executor bun.IDB) error {
            return auditedInsert(auditRuntime(runtimeInstance), executor, instance.tracker, instance.recorder, persistence.AuditEntityUser, user.Id, newUserRow(user))
        },
    )
    if nil != insertErr {
        return asAccountKeyAlreadyExists(insertErr)
    }

    if nil == noticeWriter {
        return nil
    }

    return noticeWriter(runtimeInstance, melodybunorm.Executor(runtimeInstance, instance.database), user.Id)
}

func (instance *bunUserRepository) Update(runtimeInstance melodycontainercontract.Runtime, id string, change UserChange, guard UserGuard) (_ *entity.User, _ *entity.User, resultErr error) {
    defer instance.markOutage.of(&resultErr)

    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.bunUserRepository.Update"); nil != refuseErr {
        return nil, nil, refuseErr
    }

    trimmedId := strings.TrimSpace(id)
    if "" == trimmedId {
        return nil, nil, fmt.Errorf("id is required")
    }

    var beforeAccount *entity.User
    var afterAccount *entity.User
    var refusal error

    txErr := melodybunorm.RunInTransaction(auditRuntime(runtimeInstance), instance.database, melodybunorm.TransactionOptions{}, func(transactionRuntime melodycontainercontract.Runtime) error {
        ctx := transactionRuntime.Context()
        tx := melodybunorm.Executor(transactionRuntime, instance.database)

        before, found, lockErr := lockUserRow(ctx, tx, trimmedId)
        if nil != lockErr || false == found {
            return lockErr
        }

        current := before.toEntity()
        if refusal = admittedBy(guard, current); nil != refusal {
            return nil
        }

        changed := change.applyTo(current)
        if refusal = validateUser(changed); nil != refusal {
            return nil
        }

        takenByAnother, takenErr := usernameTakenByAnother(ctx, tx, changed.Username, trimmedId)
        if nil != takenErr {
            return takenErr
        }

        if true == takenByAnother {
            refusal = ErrUsernameAlreadyExists

            return nil
        }

        emailTaken, emailErr := emailTakenByAnother(ctx, tx, changed.Email, trimmedId)
        if nil != emailErr {
            return emailErr
        }

        if true == emailTaken {
            refusal = ErrEmailAlreadyExists

            return nil
        }

        after := newUserRow(changed)
        if _, updateErr := tx.NewUpdate().Model(after).WherePK().Exec(ctx); nil != updateErr {
            return updateErr
        }

        recordErr := recordUpdateWhenChanged(transactionRuntime, instance.recorder, persistence.AuditEntityUser, trimmedId, before, after)
        if nil != recordErr {
            return recordErr
        }

        beforeAccount = current
        afterAccount = after.toEntity()

        return nil
    })
    if nil != refusal {
        return nil, nil, refusal
    }

    if nil != txErr {
        if keyErr := asAccountKeyAlreadyExists(txErr); true == errors.Is(keyErr, ErrUsernameAlreadyExists) || true == errors.Is(keyErr, ErrEmailAlreadyExists) {
            return nil, nil, keyErr
        }

        return nil, nil, exception.NewError(
            "updating the "+persistence.AuditEntityUser+" "+trimmedId+" did not complete",
            exceptioncontract.Context{"entity": persistence.AuditEntityUser, "operation": "update", "id": trimmedId},
            txErr,
        )
    }

    return beforeAccount, afterAccount, nil
}

func lockUserRow(ctx context.Context, tx bun.IDB, id string) (*userRow, bool, error) {
    row := &userRow{Id: id}

    selectErr := tx.NewSelect().Model(row).WherePK().For("UPDATE").Scan(ctx)
    if true == errors.Is(selectErr, sql.ErrNoRows) {
        return nil, false, nil
    }
    if nil != selectErr {
        return nil, false, selectErr
    }

    return row, true, nil
}

func (instance *bunUserRepository) GrantRole(runtimeInstance melodycontainercontract.Runtime, id string, role string) (_ *entity.User, _ GrantRoleOutcome, resultErr error) {
    defer instance.markOutage.of(&resultErr)

    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.bunUserRepository.GrantRole"); nil != refuseErr {
        return nil, GrantRoleAccountAbsent, refuseErr
    }

    trimmedId := strings.TrimSpace(id)
    if "" == trimmedId {
        return nil, GrantRoleAccountAbsent, fmt.Errorf("id is required")
    }

    outcome := GrantRoleAccountAbsent
    var account *entity.User

    txErr := melodybunorm.RunInTransaction(auditRuntime(runtimeInstance), instance.database, melodybunorm.TransactionOptions{}, func(transactionRuntime melodycontainercontract.Runtime) error {
        ctx := transactionRuntime.Context()
        tx := melodybunorm.Executor(transactionRuntime, instance.database)

        before, found, lockErr := lockUserRow(ctx, tx, trimmedId)
        if nil != lockErr || false == found {
            return lockErr
        }

        current := before.toEntity()
        if true == holdsRole(current.Roles, role) {
            outcome = GrantRoleAlreadyHeld
            account = current

            return nil
        }

        after := newUserRow(entity.NewUser(
            current.Id,
            current.Username,
            current.Email,
            current.Password,
            append(append([]string{}, current.Roles...), role),
        ))

        if _, updateErr := tx.NewUpdate().Model(after).WherePK().Exec(ctx); nil != updateErr {
            return updateErr
        }

        recordErr := instance.recorder.RecordUpdate(
            transactionRuntime,
            persistence.AuditEntityUser,
            trimmedId,
            before,
            after,
            melodyaudit.RecordOptions{},
        )
        if nil != recordErr {
            return recordErr
        }

        /* the account the transaction wrote, not a read after the commit an admin door may have changed */
        outcome = GrantRoleGranted
        account = after.toEntity()

        return nil
    })
    if nil != txErr {
        return nil, GrantRoleAccountAbsent, exception.NewError(
            "granting a role did not complete on the "+persistence.AuditEntityUser+" "+trimmedId,
            exceptioncontract.Context{"entity": persistence.AuditEntityUser, "operation": "grant role", "id": trimmedId, "role": role},
            txErr,
        )
    }

    return account, outcome, nil
}

func (instance *bunUserRepository) DeletedAccountRecorded(runtimeInstance melodycontainercontract.Runtime, id string) (_ bool, resultErr error) {
    defer instance.markOutage.of(&resultErr)

    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.bunUserRepository.DeletedAccountRecorded"); nil != refuseErr {
        return false, refuseErr
    }

    if "" == strings.TrimSpace(id) {
        return false, nil
    }

    /* the audit column's collation may fold case or pad spaces, so the recorded spellings are read and the deletion counts only for the exact one */
    var recordedIdList []string
    selectErr := melodybunorm.Executor(runtimeInstance, instance.database).NewSelect().
        Table(persistence.AuditTable).
        ColumnExpr("DISTINCT entity_id").
        Where("entity = ?", persistence.AuditEntityUser).
        Where("entity_id = ?", id).
        Where("operation = ?", melodyaudit.OperationDelete).
        Scan(runtimeInstance.Context(), &recordedIdList)
    if nil != selectErr {
        return false, selectErr
    }

    return true == slices.Contains(recordedIdList, id), nil
}

func (instance *bunUserRepository) DeleteById(runtimeInstance melodycontainercontract.Runtime, id string, guard UserGuard) (_ *entity.User, resultErr error) {
    defer instance.markOutage.of(&resultErr)

    if refuseErr := melodycontainercontract.RefuseNilRuntime(runtimeInstance, "repository.bunUserRepository.DeleteById"); nil != refuseErr {
        return nil, refuseErr
    }

    trimmedId := strings.TrimSpace(id)
    if "" == trimmedId {
        return nil, fmt.Errorf("id is required")
    }

    var removed *entity.User
    var refusal error

    txErr := melodybunorm.RunInTransaction(auditRuntime(runtimeInstance), instance.database, melodybunorm.TransactionOptions{}, func(transactionRuntime melodycontainercontract.Runtime) error {
        ctx := transactionRuntime.Context()
        tx := melodybunorm.Executor(transactionRuntime, instance.database)

        before, found, lockErr := lockUserRow(ctx, tx, trimmedId)
        if nil != lockErr || false == found {
            return lockErr
        }

        current := before.toEntity()
        if refusal = admittedBy(guard, current); nil != refusal {
            return nil
        }

        if _, deleteErr := tx.NewDelete().Model(before).WherePK().Exec(ctx); nil != deleteErr {
            return deleteErr
        }

        recordErr := instance.recorder.RecordDelete(transactionRuntime, persistence.AuditEntityUser, trimmedId, before, melodyaudit.RecordOptions{})
        if nil != recordErr {
            return recordErr
        }

        removed = current

        return nil
    })
    if nil != refusal {
        return nil, refusal
    }

    if nil != txErr {
        return nil, exception.NewError(
            "deleting the "+persistence.AuditEntityUser+" "+trimmedId+" did not complete",
            exceptioncontract.Context{"entity": persistence.AuditEntityUser, "operation": "delete", "id": trimmedId},
            txErr,
        )
    }

    return removed, nil
}

var ErrUsernameAlreadyExists = errors.New("username already exists")

func asUsernameAlreadyExists(writeErr error) error {
    if nil == writeErr {
        return nil
    }

    if false == errorChainNamesKey(writeErr, migration.UserUsernameIndexName) {
        return writeErr
    }

    return ErrUsernameAlreadyExists
}

func asAccountKeyAlreadyExists(writeErr error) error {
    if true == errorChainNamesKey(writeErr, migration.UserEmailIndexName) {
        return ErrEmailAlreadyExists
    }

    return asUsernameAlreadyExists(writeErr)
}

func errorChainNamesKey(err error, indexName string) bool {
    return errorChainHolds(err, func(text string) bool {
        return duplicateRefusalNamesKey(text, indexName)
    })
}

func errorChainHolds(err error, holds func(text string) bool) bool {
    remainingLinks := errorChainLinkLimit

    var walk func(link error) bool
    walk = func(link error) bool {
        if nil == link || 0 == remainingLinks {
            return false
        }
        remainingLinks--

        if true == holds(link.Error()) {
            return true
        }

        if joined, isJoined := link.(interface{ Unwrap() []error }); true == isJoined {
            for _, branch := range joined.Unwrap() {
                if true == walk(branch) {
                    return true
                }
            }

            return false
        }

        return walk(errors.Unwrap(link))
    }

    return walk(err)
}

const errorChainLinkLimit = 64

/* the last clause is read, because the duplicated value is rendered unescaped before it and may spell a clause itself */
func duplicateRefusalNamesKey(text string, indexName string) bool {
    const keyClause = "for key '"

    clauseStart := strings.LastIndex(text, keyClause)
    if -1 == clauseStart {
        return false
    }

    key := text[clauseStart+len(keyClause):]
    keyEnd := strings.Index(key, "'")
    if -1 == keyEnd {
        return false
    }
    key = key[:keyEnd]

    return key == indexName || true == strings.HasSuffix(key, "."+indexName)
}

func usernameTakenByAnother(ctx context.Context, database bun.IDB, username string, excludedId string) (bool, error) {
    wanted := NormalizedUsername(username)
    if "" == wanted {
        return false, nil
    }

    count, countErr := usernameTakenByAnotherQuery(database, wanted, excludedId).Count(ctx)
    if nil != countErr {
        return false, countErr
    }

    return 0 < count, nil
}

func emailTakenByAnother(ctx context.Context, database bun.IDB, email string, excludedId string) (bool, error) {
    count, countErr := database.
        NewSelect().
        Model((*userRow)(nil)).
        Where("email = ?", NormalizedEmail(email)).
        Where("id != ?", excludedId).
        Count(ctx)
    if nil != countErr {
        return false, countErr
    }

    return 0 < count, nil
}

/* the folded column under its binary collation, so it admits exactly the spellings NormalizedUsername makes one */
func userByUsernameQuery(executor bun.IDB, row *userRow, wanted string) *bun.SelectQuery {
    return executor.
        NewSelect().
        Model(row).
        Where("username_normalized = ?", wanted).
        Limit(1)
}

func usernameTakenByAnotherQuery(database bun.IDB, wanted string, excludedId string) *bun.SelectQuery {
    return database.
        NewSelect().
        Model((*userRow)(nil)).
        Where("username_normalized = ?", wanted).
        Where("id != ?", excludedId)
}

var _ UserRepository = (*bunUserRepository)(nil)
