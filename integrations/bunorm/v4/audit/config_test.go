package audit

import (
    "context"
    "database/sql"
    "errors"
    "fmt"
    "reflect"
    "slices"
    "strings"
    "sync"
    "testing"

    "github.com/go-sql-driver/mysql"
    "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect/mysqldialect"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
)

func TestRegistry_RejectsInvalidDefaultTableName(t *testing.T) {
    defer func() {
        recoveredErr, isError := recover().(error)
        if false == isError {
            t.Fatalf("expected a panic for an invalid default table name")
        }

        if "RegistryConfig.DefaultTable" != exception.LogContext(recoveredErr, exception.LogContextOptions{})["field"] {
            t.Fatalf("expected the refusal to name RegistryConfig.DefaultTable, got %v", recoveredErr)
        }
    }()

    NewRegistry(RegistryConfig{DefaultTable: "audit; DROP TABLE users"})
}

func TestRegistry_RejectsInvalidEntityTableName(t *testing.T) {
    defer func() {
        recoveredErr, isError := recover().(error)
        if false == isError {
            t.Fatalf("expected a panic for an invalid entity table name")
        }

        if "EntityOptions.Table" != exception.LogContext(recoveredErr, exception.LogContextOptions{})["field"] {
            t.Fatalf("expected the refusal to name EntityOptions.Table, got %v", recoveredErr)
        }
    }()

    NewRegistry(RegistryConfig{DefaultTable: "melody_audit"}).Register("order", EntityOptions{Table: "orders`; DROP"})
}

func TestRegistry_RefusesAnAuditTableThatIsTheTransactionTable(t *testing.T) {
    for name, build := range map[string]struct {
        field string
        call  func()
    }{
        "default table":          {field: "RegistryConfig.DefaultTable", call: func() { NewRegistry(RegistryConfig{DefaultTable: DefaultTransactionTable}) }},
        "default table by case":  {field: "RegistryConfig.DefaultTable", call: func() { NewRegistry(RegistryConfig{DefaultTable: "Trail", TransactionTable: "trail"}) }},
        "configured transaction": {field: "RegistryConfig.DefaultTable", call: func() { NewRegistry(RegistryConfig{TransactionTable: DefaultTable}) }},
        "entity table":           {field: "EntityOptions.Table", call: func() { NewRegistry(RegistryConfig{}).Register("order", EntityOptions{Table: DefaultTransactionTable}) }},
    } {
        t.Run(name, func(t *testing.T) {
            defer func() {
                recoveredErr, isError := recover().(error)
                if false == isError {
                    t.Fatalf("expected a panic for an audit table that is the transaction table")
                }

                if build.field != exception.LogContext(recoveredErr, exception.LogContextOptions{})["field"] {
                    t.Fatalf("expected the refusal to name %s, got %v", build.field, recoveredErr)
                }
            }()

            build.call()
        })
    }
}

func TestNewRegistry_CopiesTheGlobalIgnoredFields(t *testing.T) {
    fields := []string{"secret"}
    registry := NewRegistry(RegistryConfig{DefaultTable: "melody_audit", GlobalIgnoredFields: fields})

    fields[0] = "email"

    ignored := registry.ignoredFieldsFor("any")
    if _, has := ignored["secret"]; false == has {
        t.Fatalf("expected the registry to keep the field set it was constructed with")
    }
    if _, has := ignored["email"]; true == has {
        t.Fatalf("expected the caller's later mutation of the slice to stay the caller's")
    }
}

func TestRegistry_RegisterConcurrentWithReadsIsSafe(t *testing.T) {
    registry := NewRegistry(RegistryConfig{DefaultTable: "melody_audit"})

    var wait sync.WaitGroup

    for index := 0; index < 8; index++ {
        wait.Add(2)

        entity := fmt.Sprintf("entity_%d", index)

        go func() {
            defer wait.Done()
            registry.Register(entity, EntityOptions{Table: fmt.Sprintf("audit_%s", entity), IgnoredFields: []string{"secret"}})
        }()

        go func() {
            defer wait.Done()
            _ = registry.tableFor(entity)
            _ = registry.capturesDeleteBeforeImageFor(entity)
            _ = registry.ignoredFieldsFor(entity)
            _ = registry.distinctTables()
        }()
    }

    wait.Wait()

    for index := 0; index < 8; index++ {
        entity := fmt.Sprintf("entity_%d", index)
        if "audit_"+entity != registry.tableFor(entity) {
            t.Fatalf("expected every concurrent registration kept, %s reads %q", entity, registry.tableFor(entity))
        }
    }
}

func TestRegistry_EnsureSchemaRefusesAnAbsentRuntimeBeforeAnyStatement(t *testing.T) {
    registry := NewRegistry(RegistryConfig{DefaultTable: "melody_audit"})

    var typedNilRuntime containercontract.Runtime = (*nilRuntimeForAudit)(nil)
    for _, runtimeInstance := range []containercontract.Runtime{nil, typedNilRuntime, contextlessRuntimeForAudit{}} {
        schemaErr := registry.EnsureSchema(runtimeInstance, newTestDatabase())
        if nil == schemaErr || false == strings.Contains(schemaErr.Error(), "the runtime is nil or carries no context") {
            t.Fatalf("expected the absent runtime refused before any statement, got %v", schemaErr)
        }
    }
}

type nilRuntimeForAudit struct {
    containercontract.Runtime
}

type contextlessRuntimeForAudit struct {
    containercontract.Runtime
}

func (instance contextlessRuntimeForAudit) Context() context.Context {
    return nil
}

func TestRegistry_EnsureSchemaRunsUnderTheRuntimesContext(t *testing.T) {
    registry := NewRegistry(RegistryConfig{DefaultTable: "melody_audit"})
    cancelledContext, cancel := context.WithCancel(context.Background())
    cancel()

    schemaErr := registry.EnsureSchema(auditTestRuntime(cancelledContext), newTestDatabase())
    if nil == schemaErr || false == errors.Is(schemaErr, context.Canceled) {
        t.Fatalf("expected the statement run under the runtime's cancelled context, got %v", schemaErr)
    }
}

func TestRegistry_EnsureSchemaNamesTheTableItCouldNotCreate(t *testing.T) {
    registry := NewRegistry(RegistryConfig{DefaultTable: "melody_audit"})

    schemaErr := registry.EnsureSchema(auditTestRuntime(context.Background()), newTestDatabase())
    if nil == schemaErr {
        t.Fatalf("expected the offline database to fail the schema creation")
    }

    if false == strings.Contains(schemaErr.Error(), "could not create the audit transaction table") {
        t.Fatalf("expected the failure to say which step broke, got: %v", schemaErr)
    }

    logContext := exception.LogContext(schemaErr, exception.LogContextOptions{})
    if DefaultTransactionTable != logContext["table"] {
        t.Fatalf("expected the failure to name the table, got context: %v", logContext)
    }
}

func TestRegistry_RegisterCopiesTheIgnoredFields(t *testing.T) {
    ignoredFields := make([]string, 1, 4)
    ignoredFields[0] = "password"

    registry := NewRegistry(RegistryConfig{DefaultTable: "audit_log"})
    registry.Register("account", EntityOptions{IgnoredFields: ignoredFields})

    ignoredFields[0] = "email"
    _ = append(ignoredFields, "token")

    ignored := registry.ignoredFieldsFor("account")
    if _, isIgnored := ignored["password"]; false == isIgnored {
        t.Fatalf("expected the registered field kept, got %v", ignored)
    }

    if _, isIgnored := ignored["email"]; true == isIgnored {
        t.Fatalf("expected the caller's later write not to reach the registry, got %v", ignored)
    }
}

func TestRegistry_EnsureSchemaNamesTheTransactionTableUnquotedAsTheAuditTables(t *testing.T) {
    registry := NewRegistry(RegistryConfig{DefaultTable: "Audit_Trail", TransactionTable: "Audit_Tx"})

    scripted := &scriptedDatabase{}
    database := bun.NewDB(sql.OpenDB(&scriptedConnector{database: scripted}), mysqldialect.New())

    if schemaErr := registry.EnsureSchema(auditTestRuntime(context.Background()), database); nil != schemaErr {
        t.Fatalf("ensure schema: %v", schemaErr)
    }

    for _, prefix := range []string{"CREATE TABLE IF NOT EXISTS Audit_Tx ", "CREATE TABLE IF NOT EXISTS Audit_Trail "} {
        if false == slices.ContainsFunc(scripted.statements, func(statement string) bool { return true == strings.HasPrefix(statement, prefix) }) {
            t.Fatalf("expected a statement starting %q, got %q", prefix, scripted.statements)
        }
    }
}

func TestRegistry_EnsureSchemaIndexesEveryAuditTableByRowAndByTransaction(t *testing.T) {
    registry := NewRegistry(RegistryConfig{})
    registry.Register("billing_invoice", EntityOptions{Table: "billing_audit"})

    scripted := &scriptedDatabase{}
    database := bun.NewDB(sql.OpenDB(&scriptedConnector{database: scripted}), mysqldialect.New())

    if schemaErr := registry.EnsureSchema(auditTestRuntime(context.Background()), database); nil != schemaErr {
        t.Fatalf("ensure schema: %v", schemaErr)
    }

    if false == slices.ContainsFunc(scripted.statements, func(statement string) bool {
        return true == strings.HasPrefix(statement, "CREATE TABLE IF NOT EXISTS billing_audit") && true == strings.Contains(statement, "`changes` longtext")
    }) {
        t.Fatalf("expected the audit table's changes column a longtext on mysql, got %q", scripted.statements)
    }

    for _, expected := range []string{
        "CREATE INDEX melody_audit_entity_idx ON melody_audit (entity, entity_id)",
        "CREATE INDEX melody_audit_transaction_idx ON melody_audit (transaction_id)",
        "CREATE INDEX billing_audit_entity_idx ON billing_audit (entity, entity_id)",
        "CREATE INDEX billing_audit_transaction_idx ON billing_audit (transaction_id)",
    } {
        if false == slices.Contains(scripted.statements, expected) {
            t.Fatalf("expected %q, got %q", expected, scripted.statements)
        }
    }

    duplicate := &scriptedDatabase{execErr: func(query string) error {
        if true == strings.HasPrefix(query, "CREATE INDEX") {
            return &mysql.MySQLError{Number: 1061, Message: "Duplicate key name"}
        }

        return nil
    }}
    if schemaErr := registry.EnsureSchema(auditTestRuntime(context.Background()), bun.NewDB(sql.OpenDB(&scriptedConnector{database: duplicate}), mysqldialect.New())); nil != schemaErr {
        t.Fatalf("expected an index already there read as done, got %v", schemaErr)
    }

    refused := &scriptedDatabase{execErr: func(query string) error {
        if true == strings.HasPrefix(query, "CREATE INDEX") {
            return &mysql.MySQLError{Number: 1142, Message: "INDEX command denied"}
        }

        return nil
    }}
    schemaErr := registry.EnsureSchema(auditTestRuntime(context.Background()), bun.NewDB(sql.OpenDB(&scriptedConnector{database: refused}), mysqldialect.New()))
    if nil == schemaErr || "melody_audit_entity_idx" != exception.LogContext(schemaErr, exception.LogContextOptions{})["index"] {
        t.Fatalf("expected any other refusal to fail naming the index, got %v", schemaErr)
    }
}

func TestMysqlEntrySchema_CarriesEveryColumnOfEntry(t *testing.T) {
    entryType := reflect.TypeOf(Entry{})
    schemaType := reflect.TypeOf(mysqlEntrySchema{})

    var schemaTags []string
    for index := 0; index < schemaType.NumField(); index++ {
        schemaTags = append(schemaTags, schemaType.Field(index).Name+" "+schemaType.Field(index).Tag.Get("bun"))
    }

    var entryTags []string
    for index := 0; index < entryType.NumField(); index++ {
        field := entryType.Field(index)
        if false == field.IsExported() {
            continue
        }

        tag := field.Tag.Get("bun")
        if "Changes" == field.Name {
            tag = strings.Replace(tag, "type:text", "type:longtext", 1)
        }
        entryTags = append(entryTags, field.Name+" "+tag)
    }

    if false == slices.Equal(entryTags, schemaTags) {
        t.Fatalf("expected the mysql schema to carry Entry's columns with changes a longtext:\n%q\n%q", entryTags, schemaTags)
    }
}

func TestAuditIndexName_CutsALongTableAndTellsTwoApart(t *testing.T) {
    if "melody_audit_entity_idx" != auditIndexName("melody_audit", "entity_idx") {
        t.Fatalf("expected a short name kept, got %q", auditIndexName("melody_audit", "entity_idx"))
    }

    first := auditIndexName(strings.Repeat("a", 60)+"_one", "transaction_idx")
    second := auditIndexName(strings.Repeat("a", 60)+"_two", "transaction_idx")
    if auditIndexMaximumLength < len(first) || false == strings.HasSuffix(first, "_transaction_idx") || first == second {
        t.Fatalf("expected two long names cut apart within the limit, got %q and %q", first, second)
    }
}

func TestRegistry_EnsureSchemaLeavesTheIndexesToTheApplicationWhenUnmanaged(t *testing.T) {
    scripted := &scriptedDatabase{}
    database := bun.NewDB(sql.OpenDB(&scriptedConnector{database: scripted}), mysqldialect.New())

    if schemaErr := NewRegistry(RegistryConfig{IndexesUnmanaged: true}).EnsureSchema(auditTestRuntime(context.Background()), database); nil != schemaErr {
        t.Fatalf("ensure schema: %v", schemaErr)
    }

    for _, statement := range scripted.statements {
        if true == strings.HasPrefix(statement, "CREATE INDEX") {
            t.Fatalf("expected no index created, got %q", scripted.statements)
        }
    }
}

func TestIndexNames_AnswerTheNamesEnsureSchemaGivesWithinSixtyThreeCharacters(t *testing.T) {
    entityIndex, transactionIndex := IndexNames("melody_audit")
    if "melody_audit_entity_idx" != entityIndex || "melody_audit_transaction_idx" != transactionIndex {
        t.Fatalf("unexpected names %q %q", entityIndex, transactionIndex)
    }

    longEntity, longTransaction := IndexNames(strings.Repeat("t", 64))
    if 63 != len(longEntity) || 63 != len(longTransaction) {
        t.Fatalf("expected a long table's names cut to 63 characters, got %d and %d", len(longEntity), len(longTransaction))
    }
}

func TestRegistry_EnsureSchemaRefusesANilDatabaseByName(t *testing.T) {
    registry := NewRegistry(RegistryConfig{DefaultTable: "melody_audit"})

    schemaErr := registry.EnsureSchema(auditTestRuntime(context.Background()), nil)
    if nil == schemaErr || "audit schema database is nil" != schemaErr.Error() {
        t.Fatalf("expected the nil database refused by name, got %v", schemaErr)
    }
}

func createIndexStatements(scripted *scriptedDatabase) []string {
    created := make([]string, 0)
    for _, statement := range scripted.statements {
        if true == strings.HasPrefix(statement, "CREATE INDEX") {
            created = append(created, statement)
        }
    }

    return created
}

func TestRegistry_EnsureSchemaIndexesTheTrailByTimeOnlyWhenAsked(t *testing.T) {
    entityAndTransaction := func(table string) []string {
        return []string{
            "CREATE INDEX " + table + "_entity_idx ON " + table + " (entity, entity_id)",
            "CREATE INDEX " + table + "_transaction_idx ON " + table + " (transaction_id)",
        }
    }

    byTime := []string{"CREATE INDEX melody_audit_transaction_created_idx ON melody_audit_transaction (created_at)"}
    for _, table := range []string{"melody_audit", "audit_invoice"} {
        byTime = append(byTime, entityAndTransaction(table)...)
        byTime = append(byTime, "CREATE INDEX "+table+"_created_idx ON "+table+" (created_at, id)")
    }

    for name, testCase := range map[string]struct {
        timeIndexed bool
        expected    []string
    }{
        "left out": {expected: append(entityAndTransaction("melody_audit"), entityAndTransaction("audit_invoice")...)},
        "asked":    {timeIndexed: true, expected: byTime},
    } {
        t.Run(name, func(t *testing.T) {
            scripted := &scriptedDatabase{}
            registry := NewRegistry(RegistryConfig{TimeIndexed: testCase.timeIndexed}).Register("invoice", EntityOptions{Table: "audit_invoice"})

            if schemaErr := registry.EnsureSchema(auditTestRuntime(context.Background()), bun.NewDB(sql.OpenDB(&scriptedConnector{database: scripted}), mysqldialect.New())); nil != schemaErr {
                t.Fatalf("ensure schema: %v", schemaErr)
            }

            if created := createIndexStatements(scripted); false == slices.Equal(testCase.expected, created) {
                t.Fatalf("expected %q, got %q", testCase.expected, created)
            }
        })
    }
}

func TestNewRegistry_RefusesTimeIndexesBesideUnmanagedOnesNamingBothFields(t *testing.T) {
    defer func() {
        refusal, isRefusal := recover().(error)
        if false == isRefusal {
            t.Fatal("expected the two fields refused together")
        }

        if fields := exception.LogContext(refusal, exception.LogContextOptions{})["fields"]; false == strings.Contains(fmt.Sprint(fields), "RegistryConfig.TimeIndexed RegistryConfig.IndexesUnmanaged") {
            t.Fatalf("expected both fields named, got %v", fields)
        }
    }()

    NewRegistry(RegistryConfig{TimeIndexed: true, IndexesUnmanaged: true})
}

func TestTimeIndexName_StaysWithinSixtyThreeCharacters(t *testing.T) {
    if "melody_audit_created_idx" != TimeIndexName("melody_audit") {
        t.Fatalf("unexpected name %q", TimeIndexName("melody_audit"))
    }

    if longName := TimeIndexName(strings.Repeat("t", 64)); 63 != len(longName) || false == strings.HasSuffix(longName, "_created_idx") {
        t.Fatalf("expected a long table's name cut to 63 characters, got %q", longName)
    }
}
