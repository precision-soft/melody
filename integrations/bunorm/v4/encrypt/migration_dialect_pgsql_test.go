package encrypt

import (
    "bytes"
    "context"
    "database/sql/driver"
    "errors"
    "strings"
    "testing"

    "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect"
    "github.com/uptrace/bun/dialect/mysqldialect"
    "github.com/uptrace/bun/schema"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/exception"
)

type pgSqlNamedDialect struct {
    schema.Dialect
}

func (instance pgSqlNamedDialect) Name() dialect.Name {
    return dialect.PG
}

func onPgSql(migrator *Migrator) {
    migrator.database = bun.NewDB(migrator.database.DB, pgSqlNamedDialect{Dialect: mysqldialect.New()})
}

func pgSqlTableResponses(sealed string, standardConformingStrings string, notesType string) []scriptedSqlResponse {
    return []scriptedSqlResponse{
        {fragment: "pg_inherits", columns: []string{"nspname", "relkind", "exists"}, rows: [][]driver.Value{{"public", "r", false}}},
        {fragment: "is_nullable", columns: []string{"column_name", "is_nullable"}, rows: [][]driver.Value{{"id", "NO"}, {"notes", "YES"}, {"email", "YES"}}},
        {fragment: "pg_index", columns: []string{"relname", "attname", "unique", "indisprimary"}, rows: [][]driver.Value{{"accounts_pkey", "id", true, true}}},
        {fragment: "standard_conforming_strings", columns: []string{"current_setting"}, rows: [][]driver.Value{{standardConformingStrings}}},
        {fragment: "column_name, data_type", columns: []string{"column_name", "data_type"}, rows: [][]driver.Value{{"id", "bigint"}, {"notes", notesType}, {"email", "bytea"}}},
        {fragment: "character_maximum_length", columns: []string{"data_type", "character_maximum_length", "character_octet_length"}, rows: [][]driver.Value{{"bytea", nil, nil}}},
        {fragment: "MAX(OCTET_LENGTH(", columns: []string{"longest"}, rows: [][]driver.Value{{int64(5)}}},
        {fragment: " > ", columns: []string{"id", "notes", "email"}},
        {fragment: "ORDER BY", columns: []string{"id", "notes", "email"}, rows: [][]driver.Value{{int64(1), "alpha", "alpha@example.com"}, {int64(2), sealed, nil}}},
    }
}

func pgSqlGoldenResponses(sealed string) []scriptedSqlResponse {
    return pgSqlTableResponses(sealed, "on", "bytea")
}

const pgSqlIndexPartsStatement = `SELECT index_class.relname, attribute.attname, index_entry.indisunique AND index_entry.indpred IS NULL AND index_entry.indisvalid, index_entry.indisprimary FROM pg_catalog.pg_index index_entry JOIN pg_catalog.pg_class index_class ON index_class.oid = index_entry.indexrelid CROSS JOIN LATERAL unnest(index_entry.indkey::int2[]) WITH ORDINALITY AS index_key(attribute_number, position) LEFT JOIN pg_catalog.pg_attribute attribute ON attribute.attrelid = index_entry.indrelid AND attribute.attnum = index_key.attribute_number AND 0 < index_key.attribute_number WHERE index_entry.indrelid = to_regclass($1) AND index_key.position <= index_entry.indnkeyatts ORDER BY index_class.relname, index_key.position ["public"."accounts"]`

var pgSqlGoldenStatements = map[string][]string{
    "capacity": {
        "SELECT current_setting('standard_conforming_strings') []",
        "SELECT table_namespace.nspname, table_class.relkind::text, EXISTS (SELECT 1 FROM pg_catalog.pg_inherits inheritance WHERE inheritance.inhparent = table_class.oid) FROM pg_catalog.pg_class table_class JOIN pg_catalog.pg_namespace table_namespace ON table_namespace.oid = table_class.relnamespace WHERE table_class.oid = to_regclass($1) [\"accounts\"]",
        "SELECT column_name, is_nullable FROM information_schema.columns WHERE (table_schema, table_name) = (SELECT table_namespace.nspname::text, table_class.relname::text FROM pg_catalog.pg_class table_class JOIN pg_catalog.pg_namespace table_namespace ON table_namespace.oid = table_class.relnamespace WHERE table_class.oid = to_regclass($1)) [\"public\".\"accounts\"]",
        "SELECT column_name, data_type FROM information_schema.columns WHERE (table_schema, table_name) = (SELECT table_namespace.nspname::text, table_class.relname::text FROM pg_catalog.pg_class table_class JOIN pg_catalog.pg_namespace table_namespace ON table_namespace.oid = table_class.relnamespace WHERE table_class.oid = to_regclass($1)) [\"public\".\"accounts\"]",
    },
    "capacityForReencrypt": {
        "SELECT current_setting('standard_conforming_strings') []",
        "SELECT table_namespace.nspname, table_class.relkind::text, EXISTS (SELECT 1 FROM pg_catalog.pg_inherits inheritance WHERE inheritance.inhparent = table_class.oid) FROM pg_catalog.pg_class table_class JOIN pg_catalog.pg_namespace table_namespace ON table_namespace.oid = table_class.relnamespace WHERE table_class.oid = to_regclass($1) [\"accounts\"]",
        "SELECT column_name, is_nullable FROM information_schema.columns WHERE (table_schema, table_name) = (SELECT table_namespace.nspname::text, table_class.relname::text FROM pg_catalog.pg_class table_class JOIN pg_catalog.pg_namespace table_namespace ON table_namespace.oid = table_class.relnamespace WHERE table_class.oid = to_regclass($1)) [\"public\".\"accounts\"]",
        "SELECT column_name, data_type FROM information_schema.columns WHERE (table_schema, table_name) = (SELECT table_namespace.nspname::text, table_class.relname::text FROM pg_catalog.pg_class table_class JOIN pg_catalog.pg_namespace table_namespace ON table_namespace.oid = table_class.relnamespace WHERE table_class.oid = to_regclass($1)) [\"public\".\"accounts\"]",
    },
    "encrypt": {
        "SELECT current_setting('standard_conforming_strings') []",
        "SELECT table_namespace.nspname, table_class.relkind::text, EXISTS (SELECT 1 FROM pg_catalog.pg_inherits inheritance WHERE inheritance.inhparent = table_class.oid) FROM pg_catalog.pg_class table_class JOIN pg_catalog.pg_namespace table_namespace ON table_namespace.oid = table_class.relnamespace WHERE table_class.oid = to_regclass($1) [\"accounts\"]",
        "SELECT column_name, is_nullable FROM information_schema.columns WHERE (table_schema, table_name) = (SELECT table_namespace.nspname::text, table_class.relname::text FROM pg_catalog.pg_class table_class JOIN pg_catalog.pg_namespace table_namespace ON table_namespace.oid = table_class.relnamespace WHERE table_class.oid = to_regclass($1)) [\"public\".\"accounts\"]",
        pgSqlIndexPartsStatement,
        "SELECT column_name, data_type FROM information_schema.columns WHERE (table_schema, table_name) = (SELECT table_namespace.nspname::text, table_class.relname::text FROM pg_catalog.pg_class table_class JOIN pg_catalog.pg_namespace table_namespace ON table_namespace.oid = table_class.relnamespace WHERE table_class.oid = to_regclass($1)) [\"public\".\"accounts\"]",
        "SELECT column_name, data_type FROM information_schema.columns WHERE (table_schema, table_name) = (SELECT table_namespace.nspname::text, table_class.relname::text FROM pg_catalog.pg_class table_class JOIN pg_catalog.pg_namespace table_namespace ON table_namespace.oid = table_class.relnamespace WHERE table_class.oid = to_regclass($1)) [\"public\".\"accounts\"]",
        "SELECT \"id\", \"notes\", \"email\" FROM \"public\".\"accounts\" ORDER BY \"id\" ASC LIMIT $1 [500]",
        "UPDATE \"public\".\"accounts\" SET \"notes\" = $1, \"email\" = $2 WHERE \"id\" = $3 AND \"notes\" = $4 AND \"email\" = $5 {[]uint8:\"<sealed>\" []uint8:\"<sealed>\" string:\"1\" []uint8:\"alpha\" []uint8:\"alpha@example.com\"}",
    },
    "encryptPaged": {
        "SELECT current_setting('standard_conforming_strings') []",
        "SELECT table_namespace.nspname, table_class.relkind::text, EXISTS (SELECT 1 FROM pg_catalog.pg_inherits inheritance WHERE inheritance.inhparent = table_class.oid) FROM pg_catalog.pg_class table_class JOIN pg_catalog.pg_namespace table_namespace ON table_namespace.oid = table_class.relnamespace WHERE table_class.oid = to_regclass($1) [\"accounts\"]",
        "SELECT column_name, is_nullable FROM information_schema.columns WHERE (table_schema, table_name) = (SELECT table_namespace.nspname::text, table_class.relname::text FROM pg_catalog.pg_class table_class JOIN pg_catalog.pg_namespace table_namespace ON table_namespace.oid = table_class.relnamespace WHERE table_class.oid = to_regclass($1)) [\"public\".\"accounts\"]",
        pgSqlIndexPartsStatement,
        "SELECT column_name, data_type FROM information_schema.columns WHERE (table_schema, table_name) = (SELECT table_namespace.nspname::text, table_class.relname::text FROM pg_catalog.pg_class table_class JOIN pg_catalog.pg_namespace table_namespace ON table_namespace.oid = table_class.relnamespace WHERE table_class.oid = to_regclass($1)) [\"public\".\"accounts\"]",
        "SELECT column_name, data_type FROM information_schema.columns WHERE (table_schema, table_name) = (SELECT table_namespace.nspname::text, table_class.relname::text FROM pg_catalog.pg_class table_class JOIN pg_catalog.pg_namespace table_namespace ON table_namespace.oid = table_class.relnamespace WHERE table_class.oid = to_regclass($1)) [\"public\".\"accounts\"]",
        "SELECT \"id\", \"notes\", \"email\" FROM \"public\".\"accounts\" ORDER BY \"id\" ASC LIMIT $1 [2]",
        "UPDATE \"public\".\"accounts\" SET \"notes\" = $1, \"email\" = $2 WHERE \"id\" = $3 AND \"notes\" = $4 AND \"email\" = $5 {[]uint8:\"<sealed>\" []uint8:\"<sealed>\" string:\"1\" []uint8:\"alpha\" []uint8:\"alpha@example.com\"}",
        "SELECT \"id\", \"notes\", \"email\" FROM \"public\".\"accounts\" WHERE \"id\" > $1 ORDER BY \"id\" ASC LIMIT $2 [2 2]",
    },
    "encryptBound": {
        "SELECT current_setting('standard_conforming_strings') []",
        "SELECT table_namespace.nspname, table_class.relkind::text, EXISTS (SELECT 1 FROM pg_catalog.pg_inherits inheritance WHERE inheritance.inhparent = table_class.oid) FROM pg_catalog.pg_class table_class JOIN pg_catalog.pg_namespace table_namespace ON table_namespace.oid = table_class.relnamespace WHERE table_class.oid = to_regclass($1) [\"accounts\"]",
        "SELECT column_name, is_nullable FROM information_schema.columns WHERE (table_schema, table_name) = (SELECT table_namespace.nspname::text, table_class.relname::text FROM pg_catalog.pg_class table_class JOIN pg_catalog.pg_namespace table_namespace ON table_namespace.oid = table_class.relnamespace WHERE table_class.oid = to_regclass($1)) [\"public\".\"accounts\"]",
        pgSqlIndexPartsStatement,
        "SELECT column_name, data_type FROM information_schema.columns WHERE (table_schema, table_name) = (SELECT table_namespace.nspname::text, table_class.relname::text FROM pg_catalog.pg_class table_class JOIN pg_catalog.pg_namespace table_namespace ON table_namespace.oid = table_class.relnamespace WHERE table_class.oid = to_regclass($1)) [\"public\".\"accounts\"]",
        "SELECT column_name, data_type FROM information_schema.columns WHERE (table_schema, table_name) = (SELECT table_namespace.nspname::text, table_class.relname::text FROM pg_catalog.pg_class table_class JOIN pg_catalog.pg_namespace table_namespace ON table_namespace.oid = table_class.relnamespace WHERE table_class.oid = to_regclass($1)) [\"public\".\"accounts\"]",
        "SELECT \"id\", \"notes\", \"email\" FROM \"public\".\"accounts\" ORDER BY \"id\" ASC LIMIT $1 [500]",
        "UPDATE \"public\".\"accounts\" SET \"notes\" = $1, \"email\" = $2 WHERE \"id\" = $3 AND \"notes\" = $4 AND \"email\" = $5 {[]uint8:\"<sealed>\" []uint8:\"<sealed>\" string:\"1\" []uint8:\"alpha\" []uint8:\"alpha@example.com\"}",
        "UPDATE \"public\".\"accounts\" SET \"notes\" = $1 WHERE \"id\" = $2 AND \"notes\" = $3 {[]uint8:\"<sealed>\" string:\"2\" []uint8:\"<sealed>\"}",
    },
    "encryptDeterministic": {
        "SELECT current_setting('standard_conforming_strings') []",
        "SELECT table_namespace.nspname, table_class.relkind::text, EXISTS (SELECT 1 FROM pg_catalog.pg_inherits inheritance WHERE inheritance.inhparent = table_class.oid) FROM pg_catalog.pg_class table_class JOIN pg_catalog.pg_namespace table_namespace ON table_namespace.oid = table_class.relnamespace WHERE table_class.oid = to_regclass($1) [\"accounts\"]",
        "SELECT column_name, is_nullable FROM information_schema.columns WHERE (table_schema, table_name) = (SELECT table_namespace.nspname::text, table_class.relname::text FROM pg_catalog.pg_class table_class JOIN pg_catalog.pg_namespace table_namespace ON table_namespace.oid = table_class.relnamespace WHERE table_class.oid = to_regclass($1)) [\"public\".\"accounts\"]",
        pgSqlIndexPartsStatement,
        "SELECT column_name, data_type FROM information_schema.columns WHERE (table_schema, table_name) = (SELECT table_namespace.nspname::text, table_class.relname::text FROM pg_catalog.pg_class table_class JOIN pg_catalog.pg_namespace table_namespace ON table_namespace.oid = table_class.relnamespace WHERE table_class.oid = to_regclass($1)) [\"public\".\"accounts\"]",
        "SELECT column_name, data_type FROM information_schema.columns WHERE (table_schema, table_name) = (SELECT table_namespace.nspname::text, table_class.relname::text FROM pg_catalog.pg_class table_class JOIN pg_catalog.pg_namespace table_namespace ON table_namespace.oid = table_class.relnamespace WHERE table_class.oid = to_regclass($1)) [\"public\".\"accounts\"]",
        "SELECT \"id\", \"notes\", \"email\" FROM \"public\".\"accounts\" ORDER BY \"id\" ASC LIMIT $1 [500]",
        "UPDATE \"public\".\"accounts\" SET \"notes\" = $1, \"email\" = $2 WHERE \"id\" = $3 AND \"notes\" = $4 AND \"email\" = $5 {[]uint8:\"<sealed>\" []uint8:\"<sealed>\" string:\"1\" []uint8:\"alpha\" []uint8:\"alpha@example.com\"}",
        "UPDATE \"public\".\"accounts\" SET \"notes\" = $1 WHERE \"id\" = $2 AND \"notes\" = $3 {[]uint8:\"<sealed>\" string:\"2\" []uint8:\"<sealed>\"}",
    },
    "encryptRefusedWrite": {
        "SELECT current_setting('standard_conforming_strings') []",
        "SELECT table_namespace.nspname, table_class.relkind::text, EXISTS (SELECT 1 FROM pg_catalog.pg_inherits inheritance WHERE inheritance.inhparent = table_class.oid) FROM pg_catalog.pg_class table_class JOIN pg_catalog.pg_namespace table_namespace ON table_namespace.oid = table_class.relnamespace WHERE table_class.oid = to_regclass($1) [\"accounts\"]",
        "SELECT column_name, is_nullable FROM information_schema.columns WHERE (table_schema, table_name) = (SELECT table_namespace.nspname::text, table_class.relname::text FROM pg_catalog.pg_class table_class JOIN pg_catalog.pg_namespace table_namespace ON table_namespace.oid = table_class.relnamespace WHERE table_class.oid = to_regclass($1)) [\"public\".\"accounts\"]",
        pgSqlIndexPartsStatement,
        "SELECT column_name, data_type FROM information_schema.columns WHERE (table_schema, table_name) = (SELECT table_namespace.nspname::text, table_class.relname::text FROM pg_catalog.pg_class table_class JOIN pg_catalog.pg_namespace table_namespace ON table_namespace.oid = table_class.relnamespace WHERE table_class.oid = to_regclass($1)) [\"public\".\"accounts\"]",
        "SELECT column_name, data_type FROM information_schema.columns WHERE (table_schema, table_name) = (SELECT table_namespace.nspname::text, table_class.relname::text FROM pg_catalog.pg_class table_class JOIN pg_catalog.pg_namespace table_namespace ON table_namespace.oid = table_class.relnamespace WHERE table_class.oid = to_regclass($1)) [\"public\".\"accounts\"]",
        "SELECT \"id\", \"notes\", \"email\" FROM \"public\".\"accounts\" ORDER BY \"id\" ASC LIMIT $1 [500]",
        "UPDATE \"public\".\"accounts\" SET \"notes\" = $1, \"email\" = $2 WHERE \"id\" = $3 AND \"notes\" = $4 AND \"email\" = $5 {[]uint8:\"<sealed>\" []uint8:\"<sealed>\" string:\"1\" []uint8:\"alpha\" []uint8:\"alpha@example.com\"}",
    },
    "encryptRefusedKey": {
        "SELECT current_setting('standard_conforming_strings') []",
        "SELECT table_namespace.nspname, table_class.relkind::text, EXISTS (SELECT 1 FROM pg_catalog.pg_inherits inheritance WHERE inheritance.inhparent = table_class.oid) FROM pg_catalog.pg_class table_class JOIN pg_catalog.pg_namespace table_namespace ON table_namespace.oid = table_class.relnamespace WHERE table_class.oid = to_regclass($1) [\"accounts\"]",
        "SELECT column_name, is_nullable FROM information_schema.columns WHERE (table_schema, table_name) = (SELECT table_namespace.nspname::text, table_class.relname::text FROM pg_catalog.pg_class table_class JOIN pg_catalog.pg_namespace table_namespace ON table_namespace.oid = table_class.relnamespace WHERE table_class.oid = to_regclass($1)) [\"public\".\"accounts\"]",
        pgSqlIndexPartsStatement,
    },
    "reencrypt": {
        "SELECT current_setting('standard_conforming_strings') []",
        "SELECT table_namespace.nspname, table_class.relkind::text, EXISTS (SELECT 1 FROM pg_catalog.pg_inherits inheritance WHERE inheritance.inhparent = table_class.oid) FROM pg_catalog.pg_class table_class JOIN pg_catalog.pg_namespace table_namespace ON table_namespace.oid = table_class.relnamespace WHERE table_class.oid = to_regclass($1) [\"accounts\"]",
        "SELECT column_name, is_nullable FROM information_schema.columns WHERE (table_schema, table_name) = (SELECT table_namespace.nspname::text, table_class.relname::text FROM pg_catalog.pg_class table_class JOIN pg_catalog.pg_namespace table_namespace ON table_namespace.oid = table_class.relnamespace WHERE table_class.oid = to_regclass($1)) [\"public\".\"accounts\"]",
        pgSqlIndexPartsStatement,
        "SELECT column_name, data_type FROM information_schema.columns WHERE (table_schema, table_name) = (SELECT table_namespace.nspname::text, table_class.relname::text FROM pg_catalog.pg_class table_class JOIN pg_catalog.pg_namespace table_namespace ON table_namespace.oid = table_class.relnamespace WHERE table_class.oid = to_regclass($1)) [\"public\".\"accounts\"]",
        "SELECT column_name, data_type FROM information_schema.columns WHERE (table_schema, table_name) = (SELECT table_namespace.nspname::text, table_class.relname::text FROM pg_catalog.pg_class table_class JOIN pg_catalog.pg_namespace table_namespace ON table_namespace.oid = table_class.relnamespace WHERE table_class.oid = to_regclass($1)) [\"public\".\"accounts\"]",
        "SELECT \"id\", \"notes\", \"email\" FROM \"public\".\"accounts\" ORDER BY \"id\" ASC LIMIT $1 [500]",
        "UPDATE \"public\".\"accounts\" SET \"notes\" = $1, \"email\" = $2 WHERE \"id\" = $3 AND \"notes\" = $4 AND \"email\" = $5 {[]uint8:\"<sealed>\" []uint8:\"<sealed>\" string:\"1\" []uint8:\"alpha\" []uint8:\"alpha@example.com\"}",
    },
    "decrypt": {
        "SELECT current_setting('standard_conforming_strings') []",
        "SELECT table_namespace.nspname, table_class.relkind::text, EXISTS (SELECT 1 FROM pg_catalog.pg_inherits inheritance WHERE inheritance.inhparent = table_class.oid) FROM pg_catalog.pg_class table_class JOIN pg_catalog.pg_namespace table_namespace ON table_namespace.oid = table_class.relnamespace WHERE table_class.oid = to_regclass($1) [\"accounts\"]",
        "SELECT column_name, is_nullable FROM information_schema.columns WHERE (table_schema, table_name) = (SELECT table_namespace.nspname::text, table_class.relname::text FROM pg_catalog.pg_class table_class JOIN pg_catalog.pg_namespace table_namespace ON table_namespace.oid = table_class.relnamespace WHERE table_class.oid = to_regclass($1)) [\"public\".\"accounts\"]",
        pgSqlIndexPartsStatement,
        "SELECT column_name, data_type FROM information_schema.columns WHERE (table_schema, table_name) = (SELECT table_namespace.nspname::text, table_class.relname::text FROM pg_catalog.pg_class table_class JOIN pg_catalog.pg_namespace table_namespace ON table_namespace.oid = table_class.relnamespace WHERE table_class.oid = to_regclass($1)) [\"public\".\"accounts\"]",
        "SELECT \"id\", \"notes\", \"email\" FROM \"public\".\"accounts\" ORDER BY \"id\" ASC LIMIT $1 [500]",
        "UPDATE \"public\".\"accounts\" SET \"notes\" = $1 WHERE \"id\" = $2 AND \"notes\" = $3 {[]uint8:\"beta\" string:\"2\" []uint8:\"<sealed>\"}",
    },
}

func TestMigrationDialect_PgSqlRendersTheStatementsOfItsGoldenList(t *testing.T) {
    assertGoldenStatements(t, pgSqlGoldenStatements, onPgSql, pgSqlGoldenResponses)
}

func TestMigrationDialect_PgSqlSendsEveryStoredAndWrittenValueAsBytes(t *testing.T) {
    migrator, stub := newScriptedMigrator(t, nil)
    onPgSql(migrator)

    sealed, sealErr := migrator.cipher.Encrypt("beta", EncryptOptions{})
    if nil != sealErr {
        t.Fatalf("seal: %v", sealErr)
    }

    stub.responses = pgSqlGoldenResponses(sealed)

    if _, runErr := migrator.MigrateEncrypt(testRuntime(), goldenSpecification); nil != runErr {
        t.Fatalf("encrypt: %v", runErr)
    }

    updates := 0
    for _, recorded := range stub.recordedArguments() {
        isUpdate := true == strings.HasPrefix(recorded.query, "UPDATE ")
        isProbe := true == strings.Contains(recorded.query, " LIKE ")
        if false == isUpdate && false == isProbe {
            continue
        }

        if true == isUpdate {
            updates++
        }

        textArguments := 0
        for _, argument := range recorded.arguments {
            if _, isText := argument.(string); true == isText {
                textArguments++
            }
        }

        if (true == isUpdate && 1 != textArguments) || (false == isUpdate && 0 != textArguments) {
            t.Fatalf("expected every value sent as bytes in %s, got %v", recorded.query, recorded.arguments)
        }
    }

    if 0 == updates {
        t.Fatalf("expected the run to write")
    }
}

func TestNumberPlaceholders_NumbersQuestionMarksOutsideQuotedTextAndQuotedIdentifiers(t *testing.T) {
    for query, expected := range map[string]string{
        "SELECT ? FROM t WHERE a = ? AND b LIKE ?":                 "SELECT $1 FROM t WHERE a = $2 AND b LIKE $3",
        `SELECT "a?b" FROM "t" WHERE "c""?" = ?`:                   `SELECT "a?b" FROM "t" WHERE "c""?" = $1`,
        "SELECT current_setting('x?') WHERE y = ? AND z = 'it''s?'": "SELECT current_setting('x?') WHERE y = $1 AND z = 'it''s?'",
        "SELECT 1":                                                  "SELECT 1",
    } {
        if numbered := numberPlaceholders(query); expected != numbered {
            t.Fatalf("expected %q, got %q", expected, numbered)
        }
    }
}

func TestPgSqlMigrationDialect_QuotesAnIdentifierWithDoubleQuotes(t *testing.T) {
    if `"we""ird"` != (pgSqlMigrationDialect{}).quoteIdentifier(`we"ird`) {
        t.Fatalf("expected a doubled double quote")
    }

    if "`we``ird`" != (mySqlMigrationDialect{}).quoteIdentifier("we`ird") {
        t.Fatalf("expected the mysql quoting kept")
    }
}

func TestPgSqlMigrationDialect_RefusesAColumnThatIsNotByteaNamingIt(t *testing.T) {
    for _, notesType := range []string{"text", "character varying", "character", ""} {
        migrator, stub := newScriptedMigrator(t, nil)
        onPgSql(migrator)
        stub.responses = pgSqlTableResponses("", "on", notesType)

        _, runErr := migrator.MigrateEncrypt(testRuntime(), goldenSpecification)
        if nil == runErr || false == strings.Contains(runErr.Error(), "only a bytea column") || false == strings.Contains(runErr.Error(), "notes") {
            t.Fatalf("%q: expected the column refused naming it, got %v", notesType, runErr)
        }

        for _, query := range runQueries(stub) {
            if true == strings.HasPrefix(query, "UPDATE ") || true == strings.Contains(query, "MAX(") {
                t.Fatalf("%q: expected nothing measured or written, got %s", notesType, query)
            }
        }
    }
}

func TestPgSqlMigrationDialect_RefusesASessionWithoutStandardConformingStrings(t *testing.T) {
    for mode, run := range migrateModeRuns {
        migrator, stub := newScriptedMigrator(t, nil)
        onPgSql(migrator)
        stub.responses = pgSqlTableResponses("", "off", "bytea")

        _, runErr := run(migrator, goldenSpecification)
        if nil == runErr || false == strings.Contains(runErr.Error(), "standard_conforming_strings") {
            t.Fatalf("%s: expected the session refused, got %v", mode, runErr)
        }

        if queries := runQueries(stub); 1 != len(queries) {
            t.Fatalf("%s: expected the setting read before any other statement, got %v", mode, queries)
        }
    }

    migrator, stub := newScriptedMigrator(t, nil)
    onPgSql(migrator)
    stub.responses = pgSqlTableResponses("", "off", "bytea")

    if capacityErr := migrator.EnsureColumnCapacity(testRuntime(), goldenSpecification); nil == capacityErr || false == strings.Contains(capacityErr.Error(), "standard_conforming_strings") {
        t.Fatalf("expected the capacity door refused as well, got %v", capacityErr)
    }
}

func TestPgSqlMigrationDialect_RefusesAnIdentifierHoldingADollarSign(t *testing.T) {
    for field, specification := range map[string]TableSpecification{
        "TableSpecification.Table":      {Table: "accounts$1", PrimaryKey: "id", Columns: []string{"notes"}},
        "TableSpecification.PrimaryKey": {Table: "accounts", PrimaryKey: "id$1", Columns: []string{"notes"}},
        "TableSpecification.Columns":    {Table: "accounts", PrimaryKey: "id", Columns: []string{"notes", "email$2"}},
    } {
        migrator, stub := newScriptedMigrator(t, nil)
        onPgSql(migrator)
        stub.responses = pgSqlGoldenResponses("")

        _, runErr := migrator.MigrateEncrypt(testRuntime(), specification)
        var refusal *exception.Error
        if false == errors.As(runErr, &refusal) || field != refusal.Context()["field"] {
            t.Fatalf("%s: expected the identifier refused naming the field, got %v", field, runErr)
        }

        if capacityErr := migrator.EnsureColumnCapacity(testRuntime(), specification); nil == capacityErr {
            t.Fatalf("%s: expected the capacity door to refuse it as well", field)
        }

        if 0 != len(runQueries(stub)) {
            t.Fatalf("%s: expected no query, got %v", field, runQueries(stub))
        }
    }

    migrator, _ := newScriptedMigrator(t, nil)
    if identifierErr := migrator.migrationDialect().judgeIdentifiers(TableSpecification{Table: "accounts$1"}); nil != identifierErr {
        t.Fatalf("expected mysql to admit the identifier, got %v", identifierErr)
    }
}

func TestPgSqlMigrationDialect_JudgesThePagingKeyByItsIndexFlagsNotItsName(t *testing.T) {
    for name, expectation := range map[string]struct {
        rows     [][]driver.Value
        nullable string
        refused  string
    }{
        "the primary key under any name":        {rows: [][]driver.Value{{"accounts_identity", "id", true, true}}, nullable: "NO"},
        "a unique not null index":               {rows: [][]driver.Value{{"accounts_code", "id", true, false}}, nullable: "NO"},
        "a unique index that admits NULL":       {rows: [][]driver.Value{{"accounts_code", "id", true, false}}, nullable: "YES", refused: "admits NULL"},
        "an index named PRIMARY that is not":    {rows: [][]driver.Value{{"PRIMARY", "id", true, false}}, nullable: "YES", refused: "admits NULL"},
        "an index read as not unique":           {rows: [][]driver.Value{{"accounts_partial", "id", false, false}}, nullable: "NO", refused: "no unique index"},
        "a part of a composite unique index":    {rows: [][]driver.Value{{"accounts_pair", "id", true, false}, {"accounts_pair", "tenant", true, false}}, nullable: "NO", refused: "composite"},
        "an expression part":                    {rows: [][]driver.Value{{"accounts_expression", nil, true, false}}, nullable: "NO", refused: "no unique index"},
    } {
        migrator, stub := newScriptedMigrator(t, nil)
        onPgSql(migrator)
        responses := pgSqlGoldenResponses("")
        responses[1] = scriptedSqlResponse{fragment: "is_nullable", columns: []string{"column_name", "is_nullable"}, rows: [][]driver.Value{{"id", expectation.nullable}, {"notes", "YES"}, {"email", "YES"}, {"tenant", "NO"}}}
        responses[2] = scriptedSqlResponse{fragment: "pg_index", columns: []string{"relname", "attname", "unique", "indisprimary"}, rows: expectation.rows}
        stub.responses = responses

        _, runErr := migrator.MigrateEncrypt(testRuntime(), goldenSpecification)
        if "" == expectation.refused {
            if nil != runErr {
                t.Fatalf("%s: expected the key admitted, got %v", name, runErr)
            }

            continue
        }

        if nil == runErr || false == strings.Contains(runErr.Error(), expectation.refused) {
            t.Fatalf("%s: expected %q, got %v", name, expectation.refused, runErr)
        }
    }
}

func TestPgSqlMigrationDialect_AUniqueIndexOverAColumnStoredInAnotherLetterCaseIsNotThePagingKey(t *testing.T) {
    for name, expectation := range map[string]struct {
        rows    [][]driver.Value
        refused bool
    }{
        "a unique index over ID beside id": {rows: [][]driver.Value{{"accounts_upper_key", "ID", true, false}}, refused: true},
        "a unique index over id beside ID": {rows: [][]driver.Value{{"accounts_lower_key", "id", true, false}}},
    } {
        migrator, stub := newScriptedMigrator(t, nil)
        onPgSql(migrator)
        responses := pgSqlGoldenResponses("")
        responses[1] = scriptedSqlResponse{fragment: "is_nullable", columns: []string{"column_name", "is_nullable"}, rows: [][]driver.Value{{"id", "NO"}, {"ID", "NO"}, {"notes", "YES"}, {"email", "YES"}}}
        responses[2] = scriptedSqlResponse{fragment: "pg_index", columns: []string{"relname", "attname", "unique", "indisprimary"}, rows: expectation.rows}
        stub.responses = responses

        _, runErr := migrator.MigrateEncrypt(testRuntime(), goldenSpecification)
        if expectation.refused != (nil != runErr && true == strings.Contains(runErr.Error(), "the paging key is not unique")) {
            t.Fatalf("%s: expected refused %t, got %v", name, expectation.refused, runErr)
        }
    }
}

func TestPgSqlMigrationDialect_WithholdsTheMessageOfAServerRefusalAndKeepsItsSqlState(t *testing.T) {
    for name, serverErr := range map[string]error{
        "pgdriver": fieldedServerError{fields: map[byte]string{'C': "23514", 'M': "new row violates check constraint with 'secret'"}},
        "pgx":      &stateServerError{state: "23514", message: "value 'secret' refused"},
    } {
        withheld, isWithheld := (pgSqlMigrationDialect{}).withholdQuotedValue(exception.NewError("wrapped", nil, serverErr))
        if false == isWithheld {
            t.Fatalf("%s: expected the refusal withheld", name)
        }

        var refusal *exception.Error
        if false == errors.As(withheld, &refusal) || "23514" != refusal.Context()["sqlState"] {
            t.Fatalf("%s: expected the SQLSTATE kept, got %v", name, withheld)
        }

        for chained := error(withheld); nil != chained; chained = errors.Unwrap(chained) {
            if true == strings.Contains(chained.Error(), "secret") {
                t.Fatalf("%s: expected the server's message withheld, got %s", name, chained.Error())
            }
        }
    }

    networkErr := errors.New("connection reset by peer")
    if passed, isWithheld := (pgSqlMigrationDialect{}).withholdQuotedValue(networkErr); true == isWithheld || networkErr != passed {
        t.Fatalf("expected a non-server error passed as it is")
    }
}

type fieldedServerError struct {
    fields map[byte]string
}

func (instance fieldedServerError) Field(field byte) string {
    return instance.fields[field]
}

func (instance fieldedServerError) Error() string {
    return instance.fields['M']
}

type stateServerError struct {
    state   string
    message string
}

func (instance *stateServerError) SQLState() string {
    return instance.state
}

func (instance *stateServerError) Error() string {
    return instance.message
}

func TestPgSqlMigrationDialect_ReadsAByteaColumnAsUnboundedAndAnyOtherAsNotACharacterColumn(t *testing.T) {
    migrator, stub := newScriptedMigrator(t, nil)
    onPgSql(migrator)
    stub.responses = pgSqlGoldenResponses("")

    width, widthErr := migrator.columnWidth(context.Background(), "accounts", "notes")
    if nil != widthErr || width < 1<<30 {
        t.Fatalf("expected bytea unbounded, got %d %v", width, widthErr)
    }

    stub.responses = []scriptedSqlResponse{{fragment: "character_maximum_length", columns: []string{"data_type", "character_maximum_length", "character_octet_length"}, rows: [][]driver.Value{{"character varying", int64(255), int64(1020)}}}}
    if _, widthErr := migrator.columnWidth(context.Background(), "accounts", "notes"); nil == widthErr || false == strings.Contains(widthErr.Error(), "not a character column") {
        t.Fatalf("expected a character varying column refused, got %v", widthErr)
    }
}

func TestPgSqlSession_RefusesAQueryUnderAnEndedContext(t *testing.T) {
    migrator, stub := newScriptedMigrator(t, nil)
    onPgSql(migrator)
    stub.responses = pgSqlGoldenResponses("")

    ctx, cancel := context.WithCancel(context.Background())
    cancel()

    if _, queryErr := migrator.queries().QueryContext(ctx, "SELECT 1"); false == errors.Is(queryErr, context.Canceled) {
        t.Fatalf("expected the query refused, got %v", queryErr)
    }

    if _, execErr := migrator.queries().ExecContext(ctx, "UPDATE t SET a = ?", 1); false == errors.Is(execErr, context.Canceled) {
        t.Fatalf("expected the write refused, got %v", execErr)
    }

    if 0 != len(runQueries(stub)) {
        t.Fatalf("expected nothing sent, got %v", runQueries(stub))
    }
}

func TestPgSqlMigrationDialect_RefusesAnIdentifierHoldingAnApostropheOrANulByName(t *testing.T) {
    for field, specification := range map[string]TableSpecification{
        "TableSpecification.Table":      {Table: "o'brien", PrimaryKey: "id", Columns: []string{"notes"}},
        "TableSpecification.PrimaryKey": {Table: "accounts", PrimaryKey: "i'd", Columns: []string{"notes"}},
        "TableSpecification.Columns":    {Table: "accounts", PrimaryKey: "id", Columns: []string{"notes", "e\x00mail"}},
    } {
        migrator, stub := newScriptedMigrator(t, nil)
        onPgSql(migrator)
        stub.responses = pgSqlGoldenResponses("")

        for door, run := range map[string]func() error{
            "MigrateEncrypt":                   func() error { _, runErr := migrator.MigrateEncrypt(testRuntime(), specification); return runErr },
            "MigrateReencrypt":                 func() error { _, runErr := migrator.MigrateReencrypt(testRuntime(), specification, "v1"); return runErr },
            "EnsureColumnCapacity":             func() error { return migrator.EnsureColumnCapacity(testRuntime(), specification) },
            "EnsureColumnCapacityForReencrypt": func() error { return migrator.EnsureColumnCapacityForReencrypt(testRuntime(), specification, "v1") },
        } {
            runErr := run()
            var refusal *exception.Error
            if false == errors.As(runErr, &refusal) || field != refusal.Context()["field"] || (false == strings.Contains(runErr.Error(), "an apostrophe") && false == strings.Contains(runErr.Error(), "a NUL")) {
                t.Fatalf("%s %s: expected the identifier refused by name, got %v", field, door, runErr)
            }
        }

        if 0 != len(runQueries(stub)) {
            t.Fatalf("%s: expected no query, got %v", field, runQueries(stub))
        }
    }
}

func TestPgSqlMigrationDialect_RefusesASchemaHoldingAnApostrophe(t *testing.T) {
    migrator, stub := newScriptedMigrator(t, nil)
    onPgSql(migrator)
    responses := pgSqlGoldenResponses("")
    responses[0] = scriptedSqlResponse{fragment: "pg_inherits", columns: []string{"nspname", "relkind", "exists"}, rows: [][]driver.Value{{"o'brien", "r", false}}}
    stub.responses = responses

    if _, runErr := migrator.MigrateEncrypt(testRuntime(), goldenSpecification); nil == runErr || false == strings.Contains(runErr.Error(), "refuses a schema holding an apostrophe") {
        t.Fatalf("expected the schema refused, got %v", runErr)
    }
}

func TestPgSqlMigrationDialect_RunsNoCapacityAggregateOverAByteaColumn(t *testing.T) {
    for name, statements := range pgSqlGoldenStatements {
        for _, statement := range statements {
            if true == strings.Contains(statement, "MAX(") {
                t.Fatalf("%s: expected no capacity aggregate, got %s", name, statement)
            }
        }
    }

    migrator, stub := newScriptedMigrator(t, nil)
    onPgSql(migrator)
    stub.responses = pgSqlGoldenResponses("")
    if capacityErr := migrator.EnsureColumnCapacityForReencrypt(testRuntime(), goldenSpecification, "v1"); nil != capacityErr {
        t.Fatalf("capacity: %v", capacityErr)
    }

    for _, query := range runQueries(stub) {
        if true == strings.Contains(query, "MAX(") || true == strings.Contains(query, "character_maximum_length") {
            t.Fatalf("expected the capacity door to stop at the column type, got %s", query)
        }
    }
}

func TestPgSqlMigrationDialect_SendsABinaryKeyAsItsBytes(t *testing.T) {
    migrator, stub := newScriptedMigrator(t, nil)
    onPgSql(migrator)
    responses := pgSqlGoldenResponses("")
    for index, response := range responses {
        switch response.fragment {
        case "column_name, data_type":
            responses[index].rows = [][]driver.Value{{"id", "bytea"}, {"notes", "bytea"}, {"email", "bytea"}}
        case "ORDER BY":
            responses[index].rows = [][]driver.Value{{[]byte{0x80, 0x00}, "alpha", nil}, {[]byte{0xff}, "beta", nil}}
        }
    }
    stub.responses = responses

    specification := goldenSpecification
    specification.BatchSize = bound.Of(2)
    if _, runErr := migrator.MigrateEncrypt(testRuntime(), specification); nil != runErr {
        t.Fatalf("encrypt: %v", runErr)
    }

    keys := 0
    for _, recorded := range stub.recordedArguments() {
        switch {
        case true == strings.HasPrefix(recorded.query, "UPDATE "):
            if key, isBytes := recorded.arguments[1].([]byte); false == isBytes || (false == bytes.Equal([]byte{0x80, 0x00}, key) && false == bytes.Equal([]byte{0xff}, key)) {
                t.Fatalf("expected the key written as its bytes, got %#v", recorded.arguments[1])
            }
            keys++
        case true == strings.Contains(recorded.query, " > "):
            if cursor, isBytes := recorded.arguments[0].([]byte); false == isBytes || false == bytes.Equal([]byte{0xff}, cursor) {
                t.Fatalf("expected the cursor sent as its bytes, got %#v", recorded.arguments[0])
            }
            keys++
        }
    }

    if 3 != keys {
        t.Fatalf("expected two writes and a next page, got %d", keys)
    }
}

func TestPgSqlSession_ReadsASingleRowUnderAnEndedContextNowhere(t *testing.T) {
    migrator, stub := newScriptedMigrator(t, nil)
    stub.contextBlind = true
    onPgSql(migrator)
    stub.responses = pgSqlGoldenResponses("")

    pinned, release, pinErr := migrator.pinSession(context.Background())
    if nil != pinErr {
        t.Fatalf("pin: %v", pinErr)
    }
    defer release()

    ctx, cancel := context.WithCancel(context.Background())
    cancel()

    if connectionErr := pinned.migrationDialect().judgeConnection(ctx, pinned.queries(), goldenSpecification); false == errors.Is(connectionErr, context.Canceled) {
        t.Fatalf("expected the single-row read refused, got %v", connectionErr)
    }

    if 0 != len(runQueries(stub)) {
        t.Fatalf("expected nothing sent, got %v", runQueries(stub))
    }
}

func TestPgSqlMigrationDialect_RefusesARelationThatIsNotATableByItsKind(t *testing.T) {
    for _, kind := range []string{"v", "m", "S", "f", "i"} {
        migrator, stub := newScriptedMigrator(t, nil)
        onPgSql(migrator)
        responses := pgSqlGoldenResponses("")
        responses[0] = scriptedSqlResponse{fragment: "pg_inherits", columns: []string{"nspname", "relkind", "exists"}, rows: [][]driver.Value{{"public", kind, false}}}
        stub.responses = responses

        if _, runErr := migrator.MigrateEncrypt(testRuntime(), goldenSpecification); nil == runErr || false == strings.Contains(runErr.Error(), "accounts is a relation of kind "+kind) {
            t.Fatalf("%s: expected the relation refused by its kind, got %v", kind, runErr)
        }

        if capacityErr := migrator.EnsureColumnCapacity(testRuntime(), goldenSpecification); nil == capacityErr || false == strings.Contains(capacityErr.Error(), "accounts is a relation of kind "+kind) {
            t.Fatalf("%s: expected the capacity door to refuse the relation by its kind, got %v", kind, capacityErr)
        }
    }
}

func TestPgSqlMigrationDialect_RefusesATableTheDatabaseDoesNotHave(t *testing.T) {
    migrator, stub := newScriptedMigrator(t, nil)
    onPgSql(migrator)
    responses := pgSqlGoldenResponses("")
    responses[0] = scriptedSqlResponse{fragment: "pg_inherits", columns: []string{"nspname", "relkind", "exists"}}
    stub.responses = responses

    if _, runErr := migrator.MigrateEncrypt(testRuntime(), goldenSpecification); nil == runErr || false == strings.Contains(runErr.Error(), "migrate names a table the database does not have: accounts") {
        t.Fatalf("expected the missing table refused, got %v", runErr)
    }
}

func TestPgSqlMigrationDialect_TheCapacityDoorsResolveOnACopyAndLeaveTheCallersMigratorUntouched(t *testing.T) {
    migrator, stub := newScriptedMigrator(t, nil)
    onPgSql(migrator)
    stub.responses = pgSqlGoldenResponses("")

    if capacityErr := migrator.EnsureColumnCapacity(testRuntime(), goldenSpecification); nil != capacityErr {
        t.Fatalf("capacity: %v", capacityErr)
    }

    if "" != migrator.relation {
        t.Fatalf("expected EnsureColumnCapacity to leave the caller's migrator unresolved, got %q", migrator.relation)
    }

    if capacityErr := migrator.EnsureColumnCapacityForReencrypt(testRuntime(), goldenSpecification, "v1"); nil != capacityErr {
        t.Fatalf("capacity for reencrypt: %v", capacityErr)
    }

    if "" != migrator.relation {
        t.Fatalf("expected EnsureColumnCapacityForReencrypt to leave the caller's migrator unresolved, got %q", migrator.relation)
    }
}
