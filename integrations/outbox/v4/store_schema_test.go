package outbox

import (
    "context"
    "database/sql"
    "errors"
    "fmt"
    "os"
    "reflect"
    "strings"
    "sync"
    "testing"

    _ "github.com/go-sql-driver/mysql"
    "github.com/precision-soft/melody/v4/exception"
    bun "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect/mysqldialect"
    "github.com/uptrace/bun/dialect/pgdialect"
    "github.com/uptrace/bun/driver/pgdriver"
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

type liveSchemaDialect struct {
    name          string
    database      func(t *testing.T) *bun.DB
    columnsQuery  string
    indexQuery    string
    expectedIndex string
    dropStatement string
}

func liveSchemaDialects() []liveSchemaDialect {
    return []liveSchemaDialect{
        {
            name: "mysql",
            database: func(t *testing.T) *bun.DB {
                dsn := os.Getenv("MYSQL_DSN")
                if "" == dsn {
                    t.Skip("MYSQL_DSN not set; skipping the live mysql schema test")
                }

                sqldb, openErr := sql.Open("mysql", dsn)
                if nil != openErr {
                    t.Fatalf("open mysql: %v", openErr)
                }

                t.Cleanup(func() {
                    sqldb.Close()
                })

                return bun.NewDB(sqldb, mysqldialect.New())
            },
            columnsQuery:  "SELECT column_name, data_type, is_nullable, COALESCE(character_maximum_length, 0) FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = ? ORDER BY ordinal_position",
            indexQuery:    "SELECT GROUP_CONCAT(column_name ORDER BY seq_in_index SEPARATOR ', ') FROM information_schema.statistics WHERE table_schema = DATABASE() AND table_name = ? AND index_name = ?",
            expectedIndex: "transport, status, id, available_at",
            dropStatement: "DROP TABLE IF EXISTS `%s`",
        },
        {
            name: "pgsql",
            database: func(t *testing.T) *bun.DB {
                dsn := os.Getenv("POSTGRES_DSN")
                if "" == dsn {
                    t.Skip("POSTGRES_DSN not set; skipping the live postgresql schema test")
                }

                sqldb := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn)))
                t.Cleanup(func() {
                    sqldb.Close()
                })

                return bun.NewDB(sqldb, pgdialect.New())
            },
            columnsQuery:  "SELECT column_name, data_type, is_nullable, COALESCE(character_maximum_length, 0) FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = $1 ORDER BY ordinal_position",
            indexQuery:    "SELECT substring(indexdef from '\\((.*)\\)') FROM pg_indexes WHERE schemaname = current_schema() AND tablename = $1 AND indexname = $2",
            expectedIndex: "transport, status, id, available_at",
            dropStatement: "DROP TABLE IF EXISTS \"%s\"",
        },
    }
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
