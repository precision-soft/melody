package audit

import (
    "context"
    "database/sql"
    "reflect"
    "slices"
    "strings"
    "testing"

    "github.com/precision-soft/melody/v4/exception"
    "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect/mysqldialect"
)

func TestDefaultTransactionTable_IsTheTableTheModelDeclares(t *testing.T) {
    if "melody_audit_transaction" != DefaultTransactionTable {
        t.Fatalf("expected the declared table name, got %q", DefaultTransactionTable)
    }

    baseModelField, exists := reflect.TypeOf(Transaction{}).FieldByName("BaseModel")
    if false == exists {
        t.Fatal("expected the model to declare a bun base model")
    }

    if false == strings.Contains(baseModelField.Tag.Get("bun"), "table:"+DefaultTransactionTable) {
        t.Fatalf("expected the model tag to name the same table as the constant, got %q", baseModelField.Tag.Get("bun"))
    }
}

func TestTransactionIdFromContext_AnswersZeroWhenNoTransactionWasOpened(t *testing.T) {
    if 0 != transactionIdFromContext(context.Background()) {
        t.Fatalf("expected no transaction id on a bare context, got %d", transactionIdFromContext(context.Background()))
    }

    type foreignTransactionKey struct{}

    foreign := context.WithValue(context.Background(), foreignTransactionKey{}, int64(7))
    if 0 != transactionIdFromContext(foreign) {
        t.Fatalf("expected a foreign key to be invisible, got %d", transactionIdFromContext(foreign))
    }

    wrongType := context.WithValue(context.Background(), transactionContextKey{}, "7")
    if 0 != transactionIdFromContext(wrongType) {
        t.Fatalf("expected a non-int64 value to read as absent, got %d", transactionIdFromContext(wrongType))
    }

    if 7 != transactionIdFromContext(context.WithValue(context.Background(), transactionContextKey{}, int64(7))) {
        t.Fatal("expected a stored transaction id to read back")
    }
}

func TestBeginTransaction_RefusesExtrasItCanNotEncodeWithoutOpeningAnything(t *testing.T) {
    runtimeInstance := auditTestRuntime(context.Background())

    answeredRuntime, id, beginErr := BeginTransaction(runtimeInstance, newTestDatabase(), TransactionOptions{Actor: "user-42", Extras: map[string]any{"channel": make(chan int)}})
    if nil == beginErr {
        t.Fatal("expected unencodable extras to be refused")
    }

    if false == strings.Contains(beginErr.Error(), "could not encode audit transaction extras") {
        t.Fatalf("expected the encoding refusal, got %v", beginErr)
    }

    if 0 != id {
        t.Fatalf("expected no transaction id on a refusal, got %d", id)
    }

    if runtimeInstance != answeredRuntime {
        t.Fatal("expected the caller's runtime to come back untouched")
    }

    if 0 != transactionIdFromContext(answeredRuntime.Context()) {
        t.Fatalf("expected no transaction id to be bound on a refusal, got %d", transactionIdFromContext(answeredRuntime.Context()))
    }
}

func TestBeginTransaction_WrapsAnInsertItCouldNotRun(t *testing.T) {
    runtimeInstance := auditTestRuntime(context.Background())

    answeredRuntime, id, beginErr := BeginTransaction(runtimeInstance, newTestDatabase(), TransactionOptions{Actor: "user-42"})
    if nil == beginErr {
        t.Fatal("expected an unreachable database to refuse")
    }

    if false == strings.Contains(beginErr.Error(), "could not open the audit transaction") {
        t.Fatalf("expected the open refusal, got %v", beginErr)
    }

    if 0 != id || runtimeInstance != answeredRuntime {
        t.Fatalf("expected nothing to be bound on a refusal, got id=%d", id)
    }
}

func beginScriptedTransaction(t *testing.T, options TransactionOptions) string {
    t.Helper()

    scripted := &scriptedDatabase{}
    database := bun.NewDB(sql.OpenDB(&scriptedConnector{database: scripted}), mysqldialect.New())

    if _, _, beginErr := BeginTransaction(auditTestRuntime(context.Background()), database, options); nil != beginErr {
        t.Fatalf("begin: %v", beginErr)
    }

    if 1 != len(scripted.statements) {
        t.Fatalf("expected one insert, got %q", scripted.statements)
    }

    return scripted.statements[0]
}

func TestBeginTransaction_RecordsTheOptionsActorAndExtras(t *testing.T) {
    statement := beginScriptedTransaction(t, TransactionOptions{Actor: "alice", Extras: map[string]any{"command": "reset"}})

    if false == strings.Contains(statement, "DEFAULT, 'alice', '{\"command\":\"reset\"}', '") {
        t.Fatalf("expected the row to carry the options' actor and extras, got %s", statement)
    }
}

func TestBeginTransaction_WithoutOptionsRecordsAnEmptyActorAndNoExtras(t *testing.T) {
    statement := beginScriptedTransaction(t, TransactionOptions{})

    if false == strings.Contains(statement, "DEFAULT, '', '', '") {
        t.Fatalf("expected an empty actor and no extras, got %s", statement)
    }
}

func TestRegistry_BeginTransactionAndEnsureSchemaUseTheConfiguredTransactionTable(t *testing.T) {
    registry := NewRegistry(RegistryConfig{TransactionTable: "billing_audit_transaction"})

    scripted := &scriptedDatabase{}
    database := bun.NewDB(sql.OpenDB(&scriptedConnector{database: scripted}), mysqldialect.New())

    if _, _, beginErr := registry.BeginTransaction(auditTestRuntime(context.Background()), database, TransactionOptions{Actor: "alice"}); nil != beginErr {
        t.Fatalf("begin: %v", beginErr)
    }

    if 1 != len(scripted.statements) || false == strings.Contains(scripted.statements[0], "INSERT INTO billing_audit_transaction ") {
        t.Fatalf("expected the insert into the configured table, got %q", scripted.statements)
    }

    schemaErr := registry.EnsureSchema(auditTestRuntime(context.Background()), newTestDatabase())
    if "billing_audit_transaction" != exception.LogContext(schemaErr, exception.LogContextOptions{})["table"] {
        t.Fatalf("expected EnsureSchema to create the configured table, got %v", schemaErr)
    }
}

func TestNewRegistry_RefusesATransactionTableThatIsNotAnIdentifierNamingTheField(t *testing.T) {
    defer func() {
        recoveredErr, isError := recover().(error)
        if false == isError || "RegistryConfig.TransactionTable" != exception.LogContext(recoveredErr, exception.LogContextOptions{})["field"] {
            t.Fatalf("expected the refusal naming RegistryConfig.TransactionTable, got %v", recoveredErr)
        }
    }()

    NewRegistry(RegistryConfig{TransactionTable: "audit; DROP TABLE users"})
}

func TestMysqlTransactionSchema_CarriesEveryColumnOfTransaction(t *testing.T) {
    transactionType := reflect.TypeOf(Transaction{})
    schemaType := reflect.TypeOf(mysqlTransactionSchema{})

    var schemaTags []string
    for index := 0; index < schemaType.NumField(); index++ {
        schemaTags = append(schemaTags, schemaType.Field(index).Name+" "+schemaType.Field(index).Tag.Get("bun"))
    }

    var transactionTags []string
    for index := 0; index < transactionType.NumField(); index++ {
        field := transactionType.Field(index)
        tag := field.Tag.Get("bun")
        if "Extras" == field.Name {
            tag = strings.Replace(tag, "type:text", "type:longtext", 1)
        }
        transactionTags = append(transactionTags, field.Name+" "+tag)
    }

    if false == slices.Equal(transactionTags, schemaTags) {
        t.Fatalf("expected the mysql schema to carry Transaction's columns with extras a longtext:\n%q\n%q", transactionTags, schemaTags)
    }
}
