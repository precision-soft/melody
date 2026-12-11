package encrypt

import (
    "context"
    "database/sql"
    "errors"
    "fmt"
    "strconv"
    "strings"

    "github.com/precision-soft/melody/v4/exception"
)

const (
    pgSqlByteaType                 = "bytea"
    pgSqlSqlStateField        byte = 'C'
    pgSqlOrdinaryTableKind         = "r"
    pgSqlPartitionedTableKind      = "p"
    pgSqlRelationNames             = "(SELECT table_namespace.nspname::text, table_class.relname::text FROM pg_catalog.pg_class table_class JOIN pg_catalog.pg_namespace table_namespace ON table_namespace.oid = table_class.relnamespace WHERE table_class.oid = to_regclass(?))"
)

type pgSqlMigrationDialect struct{}

func (instance pgSqlMigrationDialect) session(queries sqlSession) sqlSession {
    return pgSqlSession{queries: queries}
}

func (instance pgSqlMigrationDialect) quoteIdentifier(identifier string) string {
    return `"` + strings.ReplaceAll(identifier, `"`, `""`) + `"`
}

/* the relation the server resolves the quoted name to through the session's search_path, the statements schema-qualified with it */
func (instance pgSqlMigrationDialect) resolveRelation(ctx context.Context, queries sqlSession, table string) (string, error) {
    var schemaName string
    var kind string
    var inherited bool

    scanErr := scanRow(
        ctx,
        queries,
        "SELECT table_namespace.nspname, table_class.relkind::text, EXISTS (SELECT 1 FROM pg_catalog.pg_inherits inheritance WHERE inheritance.inhparent = table_class.oid)"+
            " FROM pg_catalog.pg_class table_class"+
            " JOIN pg_catalog.pg_namespace table_namespace ON table_namespace.oid = table_class.relnamespace"+
            " WHERE table_class.oid = to_regclass(?)",
        []any{instance.quoteIdentifier(table)},
        &schemaName,
        &kind,
        &inherited,
    )
    if true == errors.Is(scanErr, sql.ErrNoRows) {
        return "", exception.NewError("migrate names a table the database does not have: "+table, map[string]any{"table": table, "field": "TableSpecification.Table"}, nil)
    }

    if nil != scanErr {
        return "", exception.NewError("migrate table lookup failed", map[string]any{"table": table}, scanErr)
    }

    switch {
    case pgSqlPartitionedTableKind == kind:
    case pgSqlOrdinaryTableKind != kind:
        return "", exception.NewError(
            "migrate on postgresql reads and writes a table, "+table+" is a relation of kind "+kind,
            map[string]any{"table": table, "relationKind": kind, "field": "TableSpecification.Table"},
            nil,
        )
    case true == inherited:
        /* the parent's unique index does not hold its children's rows, which its statements read and write */
        return "", exception.NewError(
            "migrate on postgresql refuses a table with inheritance children, its key is not unique across them: "+table,
            map[string]any{"table": table, "field": "TableSpecification.Table"},
            nil,
        )
    }

    if refusedName, refused := pgSqlRefusedIdentifierCharacter(schemaName); true == refused {
        return "", exception.NewError(
            "migrate on postgresql refuses a schema holding "+refusedName+": "+strconv.Quote(schemaName),
            map[string]any{"table": table, "schema": schemaName, "field": "TableSpecification.Table"},
            nil,
        )
    }

    return instance.quoteIdentifier(schemaName) + "." + instance.quoteIdentifier(table), nil
}

func (instance pgSqlMigrationDialect) relationArgument(table string, relation string) string {
    return relation
}

func (instance pgSqlMigrationDialect) tableColumnsQuery() string {
    return "SELECT column_name, is_nullable FROM information_schema.columns WHERE (table_schema, table_name) = " + pgSqlRelationNames
}

/* a partial or not yet valid unique index is read as not unique; included columns are not parts of the key */
func (instance pgSqlMigrationDialect) indexParts(ctx context.Context, queries sqlSession, table string, relation string) ([]indexPart, error) {
    rows, queryErr := queries.QueryContext(
        ctx,
        "SELECT index_class.relname, attribute.attname, index_entry.indisunique AND index_entry.indpred IS NULL AND index_entry.indisvalid, index_entry.indisprimary"+
            " FROM pg_catalog.pg_index index_entry"+
            " JOIN pg_catalog.pg_class index_class ON index_class.oid = index_entry.indexrelid"+
            " CROSS JOIN LATERAL unnest(index_entry.indkey::int2[]) WITH ORDINALITY AS index_key(attribute_number, position)"+
            " LEFT JOIN pg_catalog.pg_attribute attribute ON attribute.attrelid = index_entry.indrelid AND attribute.attnum = index_key.attribute_number AND 0 < index_key.attribute_number"+
            " WHERE index_entry.indrelid = to_regclass(?) AND index_key.position <= index_entry.indnkeyatts"+
            " ORDER BY index_class.relname, index_key.position",
        relation,
    )
    if nil != queryErr {
        return nil, exception.NewError("migrate index lookup failed", map[string]any{"table": table}, queryErr)
    }
    defer rows.Close()

    var parts []indexPart
    for rows.Next() {
        var name string
        var column sql.NullString
        var unique bool
        var primary bool
        if scanErr := rows.Scan(&name, &column, &unique, &primary); nil != scanErr {
            return nil, exception.NewError("migrate index lookup failed", map[string]any{"table": table}, scanErr)
        }

        parts = append(parts, indexPart{name: name, column: column, nonUnique: false == unique, primary: primary})
    }

    if rowsErr := rows.Err(); nil != rowsErr {
        return nil, exception.NewError("migrate index lookup failed", map[string]any{"table": table}, rowsErr)
    }

    return parts, nil
}

func (instance pgSqlMigrationDialect) columnWidthQuery() string {
    return "SELECT data_type, character_maximum_length, character_octet_length FROM information_schema.columns WHERE (table_schema, table_name) = " + pgSqlRelationNames + " AND column_name = ?"
}

/* a bytea column has no declared width, so it bounds no seal */
func (instance pgSqlMigrationDialect) characterWidth(dataType sql.NullString, width sql.NullInt64, octetWidth sql.NullInt64) (int, bool) {
    if pgSqlByteaType != dataType.String {
        return 0, false
    }

    return clampWidthToInt(int64(^uint(0) >> 1)), true
}

/* a bytea column holds bytes, under no character set */
func (instance pgSqlMigrationDialect) columnCharsets(ctx context.Context, queries sqlSession, table string) (map[string]string, error) {
    return map[string]string{}, nil
}

func (instance pgSqlMigrationDialect) columnBytes(column string, charset string) string {
    return instance.quoteIdentifier(column)
}

func (instance pgSqlMigrationDialect) binaryComparison(column string, charset string) string {
    return instance.quoteIdentifier(column)
}

func (instance pgSqlMigrationDialect) byteLength(expression string) string {
    return "OCTET_LENGTH(" + expression + ")"
}

/* the key id runs from the first byte after the prefix to the first colon, or to the end when there is none */
func (instance pgSqlMigrationDialect) sealedLengthWithoutKeyIdQuery(relation string, column string, charset string) string {
    remainder := fmt.Sprintf("SUBSTRING(%s FROM CAST(? AS integer))", instance.binaryComparison(column, charset))

    return fmt.Sprintf(
        "SELECT MAX(OCTET_LENGTH(%s) - (SELECT CASE WHEN 0 = POSITION(CAST(':' AS bytea) IN remainder.value) THEN OCTET_LENGTH(remainder.value) ELSE POSITION(CAST(':' AS bytea) IN remainder.value) - 1 END FROM (SELECT %s AS value) remainder)) FROM %s WHERE %s LIKE ? OR %s LIKE ?",
        instance.columnBytes(column, charset),
        remainder,
        relation,
        instance.binaryComparison(column, charset),
        instance.binaryComparison(column, charset),
    )
}

/* the driver interpolates its arguments: it reads a dollar sign followed by a digit as a placeholder even inside a quoted identifier, an apostrophe as the start of a string, and drops a NUL */
func (instance pgSqlMigrationDialect) judgeIdentifiers(specification TableSpecification) error {
    named := map[string][]string{
        "TableSpecification.Table":      {specification.Table},
        "TableSpecification.PrimaryKey": {specification.PrimaryKey},
        "TableSpecification.Columns":    specification.Columns,
    }

    for _, field := range []string{"TableSpecification.Table", "TableSpecification.PrimaryKey", "TableSpecification.Columns"} {
        for _, identifier := range named[field] {
            if refusedName, refused := pgSqlRefusedIdentifierCharacter(identifier); true == refused {
                return exception.NewError(
                    "migrate on postgresql refuses an identifier holding "+refusedName+": "+strconv.Quote(identifier),
                    map[string]any{"table": specification.Table, "identifier": identifier, "field": field},
                    nil,
                )
            }
        }
    }

    return nil
}

var pgSqlRefusedIdentifierCharacters = []struct {
    character string
    name      string
}{
    {character: "$", name: "a dollar sign"},
    {character: "'", name: "an apostrophe"},
    {character: "\x00", name: "a NUL"},
}

func pgSqlRefusedIdentifierCharacter(identifier string) (string, bool) {
    for _, refused := range pgSqlRefusedIdentifierCharacters {
        if true == strings.Contains(identifier, refused.character) {
            return refused.name, true
        }
    }

    return "", false
}

/* the driver quotes a bytea argument for standard_conforming_strings; with it off the server reads backslash escapes */
func (instance pgSqlMigrationDialect) judgeConnection(ctx context.Context, queries sqlSession, specification TableSpecification) error {
    var standardConformingStrings string
    if scanErr := scanRow(ctx, queries, "SELECT current_setting('standard_conforming_strings')", nil, &standardConformingStrings); nil != scanErr {
        return exception.NewError("migrate standard_conforming_strings lookup failed", map[string]any{"table": specification.Table}, scanErr)
    }

    if "on" != strings.ToLower(standardConformingStrings) {
        return exception.NewError(
            "migrate on postgresql needs standard_conforming_strings on for the session",
            map[string]any{"table": specification.Table, "standardConformingStrings": standardConformingStrings},
            nil,
        )
    }

    return nil
}

/* the run pages a bytea key by its bytes */
func (instance pgSqlMigrationDialect) judgeSession(ctx context.Context, migrator *Migrator, specification TableSpecification, mode string) (bool, error) {
    typeByColumn, typesErr := instance.judgeByteaColumns(ctx, migrator, specification)
    if nil != typesErr {
        return false, typesErr
    }

    return pgSqlByteaType == typeByColumn[specification.PrimaryKey], nil
}

/* a bytea column is unbounded, so after its type no capacity aggregate can refuse it */
func (instance pgSqlMigrationDialect) judgeCapacityColumns(ctx context.Context, migrator *Migrator, specification TableSpecification) (bool, error) {
    if _, typesErr := instance.judgeByteaColumns(ctx, migrator, specification); nil != typesErr {
        return false, typesErr
    }

    return true, nil
}

func (instance pgSqlMigrationDialect) judgeByteaColumns(ctx context.Context, migrator *Migrator, specification TableSpecification) (map[string]string, error) {
    rows, queryErr := migrator.queries().QueryContext(
        ctx,
        "SELECT column_name, data_type FROM information_schema.columns WHERE (table_schema, table_name) = "+pgSqlRelationNames,
        migrator.relationOf(specification.Table),
    )
    if nil != queryErr {
        return nil, exception.NewError("migrate column type lookup failed", map[string]any{"table": specification.Table}, queryErr)
    }
    defer rows.Close()

    typeByColumn := map[string]string{}
    for rows.Next() {
        var column string
        var dataType string
        if scanErr := rows.Scan(&column, &dataType); nil != scanErr {
            return nil, exception.NewError("migrate column type lookup failed", map[string]any{"table": specification.Table}, scanErr)
        }

        typeByColumn[column] = dataType
    }

    if rowsErr := rows.Err(); nil != rowsErr {
        return nil, exception.NewError("migrate column type lookup failed", map[string]any{"table": specification.Table}, rowsErr)
    }

    for _, column := range specification.Columns {
        dataType := typeByColumn[column]
        if pgSqlByteaType == dataType {
            continue
        }

        return nil, exception.NewError(
            "migrate on postgresql reads and writes only a bytea column, a seal carries NUL bytes that "+dataType+" cannot hold; convert "+column+" with ALTER TABLE ... ALTER COLUMN ... TYPE bytea USING convert_to(..., 'UTF8') first",
            map[string]any{"table": specification.Table, "column": column, "dataType": dataType, "field": "TableSpecification.Columns"},
            nil,
        )
    }

    return typeByColumn, nil
}

func (instance pgSqlMigrationDialect) judgePagingKeyType(ctx context.Context, queries sqlSession, specification TableSpecification, databaseTypeName string) error {
    return nil
}

/* a bytea argument travels as bytes, so the NUL glue of a seal survives the driver */
func (instance pgSqlMigrationDialect) valueArgument(value string) any {
    return []byte(value)
}

/* a raised exception or a constraint's detail may quote the written value, so only the SQLSTATE is kept */
func (instance pgSqlMigrationDialect) withholdQuotedValue(execErr error) (error, bool) {
    sqlState := ""

    var fieldedErr interface{ Field(field byte) string }
    var stateErr interface{ SQLState() string }

    switch {
    case true == errors.As(execErr, &fieldedErr):
        sqlState = fieldedErr.Field(pgSqlSqlStateField)
    case true == errors.As(execErr, &stateErr):
        sqlState = stateErr.SQLState()
    default:
        return execErr, false
    }

    return exception.NewError("the server refused the write, SQLSTATE "+sqlState, map[string]any{"sqlState": sqlState}, errors.New(serverMessageWithheld)), true
}

/* a pinned connection hands the driver an ended context unchecked, so the session refuses it itself; a single row is read through QueryContext */
type pgSqlSession struct {
    queries sqlSession
}

func (instance pgSqlSession) QueryContext(ctx context.Context, query string, arguments ...any) (*sql.Rows, error) {
    if contextErr := ctx.Err(); nil != contextErr {
        return nil, contextErr
    }

    return instance.queries.QueryContext(ctx, numberPlaceholders(query), arguments...)
}

func (instance pgSqlSession) ExecContext(ctx context.Context, query string, arguments ...any) (sql.Result, error) {
    if contextErr := ctx.Err(); nil != contextErr {
        return nil, contextErr
    }

    return instance.queries.ExecContext(ctx, numberPlaceholders(query), arguments...)
}

func numberPlaceholders(query string) string {
    var builder strings.Builder
    builder.Grow(len(query) + 8)

    var quote byte
    number := 0
    for index := 0; index < len(query); index++ {
        character := query[index]

        switch {
        case 0 != quote:
            if quote == character {
                quote = 0
            }
        case '\'' == character || '"' == character:
            quote = character
        case '?' == character:
            number++
            builder.WriteString("$" + strconv.Itoa(number))

            continue
        }

        builder.WriteByte(character)
    }

    return builder.String()
}
