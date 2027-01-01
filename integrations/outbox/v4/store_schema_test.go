package outbox

import (
    "context"
    "database/sql"
    "errors"
    "fmt"
    "os"
    "reflect"
    "slices"
    "strings"
    "sync"
    "testing"

    _ "github.com/go-sql-driver/mysql"
    "github.com/precision-soft/melody/v4/exception"
    bun "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect/pgdialect"
)

func TestStore_SchemaStatements_MatchTheGoldenFilePerDialect(t *testing.T) {
    for _, dialectName := range []string{"mysql", "pgsql"} {
        database, _ := recordingDatabase(t, dialectName)
        store := NewStore(database, &stringCodec{}, StoreConfig{})

        statements, statementsErr := store.SchemaStatements()
        if nil != statementsErr {
            t.Fatalf("%s: unexpected error: %v", dialectName, statementsErr)
        }

        golden, readErr := os.ReadFile("testdata/schema_" + dialectName + ".sql")
        if nil != readErr {
            t.Fatalf("%s: read the golden file: %v", dialectName, readErr)
        }

        if rendered := strings.Join(statements, ";\n") + ";\n"; string(golden) != rendered {
            t.Fatalf("%s: expected the statements of the golden file\n%s\ngot\n%s", dialectName, golden, rendered)
        }
    }
}

func TestStore_SchemaStatements_CarryTheStoresTableName(t *testing.T) {
    for _, dialectName := range []string{"mysql", "pgsql"} {
        database, _ := recordingDatabase(t, dialectName)
        store := NewStore(database, &stringCodec{}, StoreConfig{TableName: "shipping_outbox"})

        statements, statementsErr := store.SchemaStatements()
        if nil != statementsErr {
            t.Fatalf("%s: unexpected error: %v", dialectName, statementsErr)
        }

        rendered := strings.Join(statements, "\n")
        if true == strings.Contains(rendered, DefaultTableName) || false == strings.Contains(rendered, "shipping_outbox_claim") || 1 > strings.Count(rendered, "shipping_outbox") {
            t.Fatalf("%s: expected every statement on the store's table and its index, got %s", dialectName, rendered)
        }
    }
}

func TestStore_SchemaStatements_RefuseAnUnknownDialectByName(t *testing.T) {
    sqldb := sql.OpenDB(&recordingConnector{})
    t.Cleanup(func() {
        sqldb.Close()
    })

    store := &Store{database: bun.NewDB(sqldb, foreignDialect{Dialect: pgdialect.New()}), tableName: DefaultTableName}

    statements, statementsErr := store.SchemaStatements()
    if nil != statements || "sqlite" != exception.LogContext(statementsErr, exception.LogContextOptions{})["dialect"] {
        t.Fatalf("expected the sqlite dialect refused by name, got %v %v", statements, statementsErr)
    }
}

func TestClaimIndexName_CutsALongTableNameWithinTheIdentifierLimitAndKeepsTwoApart(t *testing.T) {
    if "melody_outbox_claim" != claimIndexName(DefaultTableName) {
        t.Fatalf("expected <table>_claim, got %s", claimIndexName(DefaultTableName))
    }

    first := claimIndexName(strings.Repeat("a", 63) + "b")
    second := claimIndexName(strings.Repeat("a", 63) + "c")
    if maximumIndexNameLength != len(first) || maximumIndexNameLength != len(second) || first == second || false == strings.HasSuffix(first, ClaimIndexSuffix) {
        t.Fatalf("expected two distinct names of %d characters ending in the suffix, got %s %s", maximumIndexNameLength, first, second)
    }
}

type schemaColumn struct {
    name      string
    dataType  string
    nullable  string
    maxLength int64
}

func readSchemaColumns(t *testing.T, sqldb *sql.DB, query string, tableName string) []schemaColumn {
    t.Helper()

    rows, queryErr := sqldb.QueryContext(context.Background(), query, tableName)
    if nil != queryErr {
        t.Fatalf("read the columns of %s: %v", tableName, queryErr)
    }

    defer rows.Close()

    columns := []schemaColumn{}
    for rows.Next() {
        column := schemaColumn{}
        if scanErr := rows.Scan(&column.name, &column.dataType, &column.nullable, &column.maxLength); nil != scanErr {
            t.Fatalf("scan a column of %s: %v", tableName, scanErr)
        }

        columns = append(columns, column)
    }

    if 0 == len(columns) {
        t.Fatalf("expected the columns of %s, got none", tableName)
    }

    return columns
}

func TestStore_SchemaStatements_BuildTheTableTheModelDescribes(t *testing.T) {
    for _, live := range liveSchemaDialects() {
        t.Run(live.name, func(t *testing.T) {
            database := live.database(t)
            ctx := context.Background()

            const statementTable = "melody_outbox_schema_statements"
            const modelTable = "melody_outbox_schema_model"

            dropTables := func() {
                for _, tableName := range []string{statementTable, modelTable} {
                    if _, dropErr := database.DB.ExecContext(ctx, strings.Replace(live.dropStatement, "%s", tableName, 1)); nil != dropErr {
                        t.Fatalf("drop %s: %v", tableName, dropErr)
                    }
                }
            }

            dropTables()
            t.Cleanup(dropTables)

            store := NewStore(database, &stringCodec{}, StoreConfig{TableName: statementTable})
            if schemaErr := store.EnsureSchema(outboxTestRuntime(ctx)); nil != schemaErr {
                t.Fatalf("create the table from the statements: %v", schemaErr)
            }

            if _, createErr := database.NewCreateTable().Model((*Message)(nil)).ModelTableExpr(bareTableExpression, bun.Ident(modelTable)).Exec(ctx); nil != createErr {
                t.Fatalf("create the table from the model: %v", createErr)
            }

            fromStatements := readSchemaColumns(t, database.DB, live.columnsQuery, statementTable)
            fromModel := readSchemaColumns(t, database.DB, live.columnsQuery, modelTable)

            if "mysql" == live.name {
                for index := range fromModel {
                    if "payload" == fromModel[index].name && "blob" == strings.ToLower(fromModel[index].dataType) {
                        fromModel[index].dataType = "longblob"
                        fromModel[index].maxLength = 4294967295
                    }

                    if "headers" == fromModel[index].name && "text" == strings.ToLower(fromModel[index].dataType) {
                        fromModel[index].dataType = "longtext"
                        fromModel[index].maxLength = 4294967295
                    }
                }
            }

            for index := range fromStatements {
                fromStatements[index].dataType = strings.ToLower(fromStatements[index].dataType)
            }

            for index := range fromModel {
                fromModel[index].dataType = strings.ToLower(fromModel[index].dataType)
            }

            if false == reflect.DeepEqual(fromStatements, fromModel) {
                t.Fatalf("expected the statements to build the model's columns\nstatements %+v\nmodel      %+v", fromStatements, fromModel)
            }

            indexColumns := ""
            if scanErr := database.DB.QueryRowContext(ctx, live.indexQuery, statementTable, claimIndexName(statementTable)).Scan(&indexColumns); nil != scanErr || live.expectedIndex != indexColumns {
                t.Fatalf("expected the claim index on %s, got %q: %v", live.expectedIndex, indexColumns, scanErr)
            }
        })
    }
}

func TestStore_EnsureSchema_GivesAnExistingTableTheClaimIndexOnceOnEitherDialect(t *testing.T) {
    for _, live := range liveSchemaDialects() {
        t.Run(live.name, func(t *testing.T) {
            database := live.database(t)
            ctx := context.Background()

            const tableName = "melody_outbox_schema_existing"

            dropTable := func() {
                if _, dropErr := database.DB.ExecContext(ctx, strings.Replace(live.dropStatement, "%s", tableName, 1)); nil != dropErr {
                    t.Fatalf("drop %s: %v", tableName, dropErr)
                }
            }

            dropTable()
            t.Cleanup(dropTable)

            if _, createErr := database.NewCreateTable().Model((*Message)(nil)).ModelTableExpr(bareTableExpression, bun.Ident(tableName)).Exec(ctx); nil != createErr {
                t.Fatalf("create the table without its index: %v", createErr)
            }

            indexColumns := func() string {
                columns := ""
                _ = database.DB.QueryRowContext(ctx, live.indexQuery, tableName, claimIndexName(tableName)).Scan(&columns)

                return columns
            }

            if "" != indexColumns() {
                t.Fatal("expected the table created from the model to lack the claim index")
            }

            store := NewStore(database, &stringCodec{}, StoreConfig{TableName: tableName})
            for run := 1; run <= 2; run++ {
                if schemaErr := store.EnsureSchema(outboxTestRuntime(ctx)); nil != schemaErr {
                    t.Fatalf("run %d: ensure schema: %v", run, schemaErr)
                }

                if live.expectedIndex != indexColumns() {
                    t.Fatalf("run %d: expected the claim index on %s, got %q", run, live.expectedIndex, indexColumns())
                }
            }
        })
    }
}

func TestStore_EnsureSchema_RefusesAClaimIndexOnTheEarlierColumnsOnEitherDialect(t *testing.T) {
    for _, live := range liveSchemaDialects() {
        t.Run(live.name, func(t *testing.T) {
            database := live.database(t)
            ctx := context.Background()

            const tableName = "melody_outbox_schema_stale"

            dropTable := func() {
                if _, dropErr := database.DB.ExecContext(ctx, strings.Replace(live.dropStatement, "%s", tableName, 1)); nil != dropErr {
                    t.Fatalf("drop %s: %v", tableName, dropErr)
                }
            }

            dropTable()
            t.Cleanup(dropTable)

            if _, createErr := database.NewCreateTable().Model((*Message)(nil)).ModelTableExpr(bareTableExpression, bun.Ident(tableName)).Exec(ctx); nil != createErr {
                t.Fatalf("create the table without its index: %v", createErr)
            }

            if _, indexErr := database.NewCreateIndex().TableExpr(bareTableExpression, bun.Ident(tableName)).Index(claimIndexName(tableName)).Column("transport", "status", "available_at").Exec(ctx); nil != indexErr {
                t.Fatalf("create the earlier claim index: %v", indexErr)
            }

            schemaErr := NewStore(database, &stringCodec{}, StoreConfig{TableName: tableName}).EnsureSchema(outboxTestRuntime(ctx))
            if false == errors.Is(schemaErr, ErrClaimIndexStale) {
                t.Fatalf("expected the claim index on the earlier columns refused, got %v", schemaErr)
            }
        })
    }
}

func TestStore_EnsureSchema_ConcurrentCallsOnATableLackingTheClaimIndexAllSucceedOnEitherDialect(t *testing.T) {
    for _, live := range liveSchemaDialects() {
        t.Run(live.name, func(t *testing.T) {
            database := live.database(t)
            ctx := context.Background()

            const tableName = "melody_outbox_schema_concurrent"

            dropTable := func() {
                if _, dropErr := database.DB.ExecContext(ctx, strings.Replace(live.dropStatement, "%s", tableName, 1)); nil != dropErr {
                    t.Fatalf("drop %s: %v", tableName, dropErr)
                }
            }

            t.Cleanup(dropTable)

            for round := 1; round <= 3; round++ {
                dropTable()

                if _, createErr := database.NewCreateTable().Model((*Message)(nil)).ModelTableExpr(bareTableExpression, bun.Ident(tableName)).Exec(ctx); nil != createErr {
                    t.Fatalf("round %d: create the table without its index: %v", round, createErr)
                }

                store := NewStore(database, &stringCodec{}, StoreConfig{TableName: tableName})
                start := make(chan struct{})
                failures := make(chan error, 8)

                var waitGroup sync.WaitGroup
                for range 8 {
                    waitGroup.Add(1)
                    go func() {
                        defer waitGroup.Done()
                        <-start
                        failures <- store.EnsureSchema(outboxTestRuntime(ctx))
                    }()
                }

                close(start)
                waitGroup.Wait()
                close(failures)

                for schemaErr := range failures {
                    if nil != schemaErr {
                        t.Fatalf("round %d: expected every concurrent call to succeed, got %v", round, schemaErr)
                    }
                }
            }
        })
    }
}

func TestStore_EnsureSchema_ConcurrentCallsOnAFreshDatabaseAllSucceedOnEitherDialect(t *testing.T) {
    for _, live := range liveSchemaDialects() {
        t.Run(live.name, func(t *testing.T) {
            database := live.database(t)
            ctx := context.Background()

            const tableName = "melody_outbox_schema_fresh"

            dropTable := func() {
                if _, dropErr := database.DB.ExecContext(ctx, strings.Replace(live.dropStatement, "%s", tableName, 1)); nil != dropErr {
                    t.Fatalf("drop %s: %v", tableName, dropErr)
                }
            }

            t.Cleanup(dropTable)

            for round := 1; round <= 5; round++ {
                dropTable()

                store := NewStore(database, &stringCodec{}, StoreConfig{TableName: tableName})
                start := make(chan struct{})
                failures := make(chan error, 8)

                var waitGroup sync.WaitGroup
                for range 8 {
                    waitGroup.Add(1)
                    go func() {
                        defer waitGroup.Done()
                        <-start
                        failures <- store.EnsureSchema(outboxTestRuntime(ctx))
                    }()
                }

                close(start)
                waitGroup.Wait()
                close(failures)

                for schemaErr := range failures {
                    if nil != schemaErr {
                        t.Fatalf("round %d: expected every concurrent creation of the table to succeed, got %v", round, schemaErr)
                    }
                }
            }
        })
    }
}

func TestNewStore_RefusesASixtyFourCharacterTableNameOnPostgresqlOnly(t *testing.T) {
    tableName := strings.Repeat("t", 64)

    mysqlDatabase, _ := recordingDatabase(t, "mysql")
    if NewStore(mysqlDatabase, &stringCodec{}, StoreConfig{TableName: tableName}).TableName() != tableName {
        t.Fatalf("expected mysql to keep a 64-character table name")
    }

    pgsqlDatabase, _ := recordingDatabase(t, "pgsql")
    defer func() {
        if recovered := recover(); nil == recovered || false == strings.Contains(fmt.Sprint(recovered), "at most 63 characters on postgresql") {
            t.Fatalf("expected the 64-character name refused on postgresql, got %v", recovered)
        }
    }()

    NewStore(pgsqlDatabase, &stringCodec{}, StoreConfig{TableName: tableName})
}

var thirdMajorTableColumns = []string{"id", "type_name", "payload", "status", "attempts", "delivery_attempts", "available_at", "created_at", "last_error", "claim_token"}

func schemaDefectOf(err error) *exception.Error {
    for current := err; nil != current; current = errors.Unwrap(current) {
        if refusal, isRefusal := current.(*exception.Error); true == isRefusal && nil != refusal.Context()["missingColumns"] {
            return refusal
        }
    }

    return nil
}

func TestStore_AnEnqueueIntoATableOfTheThirdMajorNamesTheColumnTheDatabaseRefusedAndTheUpgradeSection(t *testing.T) {
    for dialectName, insertError := range map[string]string{
        "mysql": "Error 1054 (42S22): Unknown column 'sent_at' in 'field list'",
        "pgsql": "ERROR #42703 column \"headers\" of relation \"melody_outbox\" does not exist",
    } {
        database, connector := recordingDatabase(t, dialectName)
        connector.insertError = insertError
        store := NewStore(database, &stringCodec{}, StoreConfig{})

        enqueueErr := store.Enqueue(outboxTestRuntime(context.Background()), database, "a message", EnqueueOptions{})

        expectedColumns := []string{"sent_at"}
        if "pgsql" == dialectName {
            expectedColumns = []string{"headers"}
        }

        defect := schemaDefectOf(enqueueErr)
        if nil == defect || false == reflect.DeepEqual(expectedColumns, defect.Context()["missingColumns"]) || thirdMajorTableUpgradeSection != defect.Context()["remedy"] || store.TableName() != defect.Context()["table"] {
            t.Fatalf("%s: expected the defect naming %v, the table and the section, got %v", dialectName, expectedColumns, enqueueErr)
        }

        if false == strings.Contains(enqueueErr.Error(), "could not enqueue outbox message") || insertError != fmt.Sprint(errors.Unwrap(defect)) {
            t.Fatalf("%s: expected the enqueue failure kept around the defect and the driver's error kept under it, got %v", dialectName, enqueueErr)
        }
    }
}

func TestStore_AnEnqueueFailureThatNamesNoColumnOfTheFourthMajorIsAnsweredAsItWas(t *testing.T) {
    for _, insertError := range []string{
        "Error 1054 (42S22): Unknown column 'payload_v2' in 'field list'",
        "ERROR #40001 could not serialize access due to concurrent update",
        "ERROR #42P01 relation \"melody_outbox\" does not exist",
        "ERROR #23502 null value in column \"transport\" of relation \"melody_outbox\" violates not-null constraint",
    } {
        database, connector := recordingDatabase(t, "mysql")
        connector.insertError = insertError
        connector.tableColumns = thirdMajorTableColumns

        enqueueErr := NewStore(database, &stringCodec{}, StoreConfig{}).Enqueue(outboxTestRuntime(context.Background()), database, "a message", EnqueueOptions{})
        if nil == enqueueErr || nil != schemaDefectOf(enqueueErr) {
            t.Fatalf("%q: expected the failure answered without a schema defect, got %v", insertError, enqueueErr)
        }
    }
}

func TestStore_AClaimOrEnsureSchemaFailureOnATableThatHasTheColumnsOrDoesNotExistIsAnsweredAsItWas(t *testing.T) {
    for name, columns := range map[string][]string{
        "a table of the fourth major": append(append([]string(nil), thirdMajorTableColumns...), "sent_at", "HEADERS", "transport"),
        "no table":                    nil,
    } {
        database, connector := recordingDatabase(t, "pgsql")
        connector.createIndexFails = true
        connector.claimIndexMissing = true
        connector.tableColumns = columns

        schemaErr := NewStore(database, &stringCodec{}, StoreConfig{}).EnsureSchema(outboxTestRuntime(context.Background()))
        if nil == schemaErr || nil != schemaDefectOf(schemaErr) {
            t.Fatalf("%s: expected the failure answered without a schema defect, got %v", name, schemaErr)
        }
    }
}

func TestStore_EnsureSchemaOverATableOfTheThirdMajorNamesTheMissingColumns(t *testing.T) {
    database, connector := recordingDatabase(t, "pgsql")
    connector.createIndexFails = true
    connector.claimIndexMissing = true
    connector.tableColumns = thirdMajorTableColumns

    schemaErr := NewStore(database, &stringCodec{}, StoreConfig{}).EnsureSchema(outboxTestRuntime(context.Background()))

    if defect := schemaDefectOf(schemaErr); nil == defect || false == reflect.DeepEqual([]string{"sent_at", "headers", "transport"}, defect.Context()["missingColumns"]) {
        t.Fatalf("expected the index failure answered as the missing columns, got %v", schemaErr)
    }
}

func TestStore_ATableOfTheThirdMajorIsNamedByEnsureSchemaEnqueueAndClaimOnALiveDatabase(t *testing.T) {
    for _, liveDialect := range liveSchemaDialects() {
        t.Run(liveDialect.name, func(t *testing.T) {
            database := liveDialect.database(t)
            ctx := context.Background()
            tableName := "melody_outbox_v4_third_major_test"

            dropStatement := fmt.Sprintf(liveDialect.dropStatement, tableName)
            if _, dropErr := database.ExecContext(ctx, dropStatement); nil != dropErr {
                t.Fatalf("drop table: %v", dropErr)
            }

            t.Cleanup(func() {
                _, _ = database.ExecContext(context.Background(), dropStatement)
            })

            createStatement := fmt.Sprintf("CREATE TABLE %s (id BIGINT NOT NULL PRIMARY KEY, type_name VARCHAR(255) NOT NULL, payload TEXT NOT NULL, status VARCHAR(255) NOT NULL, attempts BIGINT NOT NULL, delivery_attempts BIGINT NOT NULL, available_at TIMESTAMP NOT NULL, created_at TIMESTAMP NOT NULL, last_error VARCHAR(255), claim_token VARCHAR(255))", tableName)
            if _, createErr := database.ExecContext(ctx, createStatement); nil != createErr {
                t.Fatalf("create a table of the third major: %v", createErr)
            }

            store := NewStore(database, &stringCodec{}, StoreConfig{TableName: tableName})
            runtimeInstance := outboxTestRuntime(ctx)

            _, claimErr := store.ClaimDueMessages(runtimeInstance, ClaimOptions{})

            for name, failure := range map[string]error{
                "EnsureSchema": store.EnsureSchema(runtimeInstance),
                "Enqueue":      store.Enqueue(runtimeInstance, database, "a message", EnqueueOptions{}),
                "ClaimDue":     claimErr,
            } {
                defect := schemaDefectOf(failure)
                expectedColumns := []any{[]string{"sent_at", "headers", "transport"}}
                if "Enqueue" == name {
                    expectedColumns = []any{[]string{"sent_at"}, []string{"headers"}, []string{"transport"}}
                }

                if nil == defect || false == slices.ContainsFunc(expectedColumns, func(columns any) bool { return reflect.DeepEqual(columns, defect.Context()["missingColumns"]) }) {
                    t.Fatalf("%s: expected the missing columns named, got %v", name, failure)
                }
            }
        })
    }
}
