package persistence

import (
    "context"
    "strings"
    "testing"

    melodyaudit "github.com/precision-soft/melody/integrations/bunorm/v4/audit"
    "github.com/uptrace/bun"
)

func recordInTransaction(t *testing.T, record func(storage *CatalogStorage, ctx context.Context) error) []string {
    t.Helper()

    database, recorder := newRecordingDatabase()
    t.Cleanup(func() { _ = database.Close() })
    storage := NewCatalogStorage(database)

    transactionErr := database.RunInTx(context.Background(), nil, func(ctx context.Context, transaction bun.Tx) error {
        return record(storage, melodyaudit.WithDatabase(ctx, transaction))
    })
    if nil != transactionErr {
        t.Fatalf("record: %v", transactionErr)
    }

    insertList := []string{}
    for _, query := range recorder.recordedQueries() {
        if true == strings.Contains(query, AuditTable) {
            insertList = append(insertList, query)
        }
    }

    return insertList
}

func TestCatalogStorage_RecordTwoFactorChangeWritesAnInsertForANewFactorAndAnUpdateOtherwiseUnderTheActor(t *testing.T) {
    for _, testCase := range []struct {
        created   bool
        operation string
    }{
        {created: true, operation: "'" + melodyaudit.OperationInsert + "'"},
        {created: false, operation: "'" + melodyaudit.OperationUpdate + "'"},
    } {
        insertList := recordInTransaction(t, func(storage *CatalogStorage, ctx context.Context) error {
            return storage.RecordTwoFactorChange(ctx, "admin-1", "user-7", "factor_enrolled", testCase.created)
        })

        if 1 != len(insertList) || false == strings.Contains(insertList[0], testCase.operation) || false == strings.Contains(insertList[0], "'"+AuditEntityTwoFactorEnrollment+"'") || false == strings.Contains(insertList[0], "'user-7'") || false == strings.Contains(insertList[0], "'admin-1'") || false == strings.Contains(insertList[0], "factor_enrolled") {
            t.Fatalf("created=%v: expected one %s audit entry of the factor under the actor, got %v", testCase.created, testCase.operation, insertList)
        }
    }
}

func TestCatalogStorage_RecordTwoFactorRemovalWritesADeleteUnderTheActor(t *testing.T) {
    insertList := recordInTransaction(t, func(storage *CatalogStorage, ctx context.Context) error {
        return storage.RecordTwoFactorRemoval(ctx, "admin-1", "user-7")
    })

    if 1 != len(insertList) || false == strings.Contains(insertList[0], "'"+melodyaudit.OperationDelete+"'") || false == strings.Contains(insertList[0], "'"+AuditEntityTwoFactorEnrollment+"'") || false == strings.Contains(insertList[0], "'user-7'") || false == strings.Contains(insertList[0], "'admin-1'") {
        t.Fatalf("expected one delete audit entry of the factor under the actor, got %v", insertList)
    }
}

func TestCatalogStorage_RecordingASecondFactorWithoutADatabaseIsRefused(t *testing.T) {
    storage := NewCatalogStorage(nil)

    if changeErr := storage.RecordTwoFactorChange(context.Background(), "admin-1", "user-7", "factor_enrolled", true); nil == changeErr {
        t.Fatalf("expected the change refused without an audit trail")
    }
    if removalErr := storage.RecordTwoFactorRemoval(context.Background(), "admin-1", "user-7"); nil == removalErr {
        t.Fatalf("expected the removal refused without an audit trail")
    }
}
