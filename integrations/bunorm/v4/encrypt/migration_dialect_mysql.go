package encrypt

import (
    "context"
    "database/sql"
    "errors"
    "fmt"
    "strings"

    "github.com/go-sql-driver/mysql"

    "github.com/precision-soft/melody/v4/exception"
)

type mySqlMigrationDialect struct{}

func (instance mySqlMigrationDialect) session(queries sqlSession) sqlSession {
    return queries
}

func (instance mySqlMigrationDialect) quoteIdentifier(identifier string) string {
    return quoteIdentifier(identifier)
}

func (instance mySqlMigrationDialect) resolveRelation(ctx context.Context, queries sqlSession, table string) (string, error) {
    return quoteIdentifier(table), nil
}

func (instance mySqlMigrationDialect) relationArgument(table string, relation string) string {
    return table
}

func (instance mySqlMigrationDialect) tableColumnsQuery() string {
    return "SELECT COLUMN_NAME, IS_NULLABLE FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ?"
}

func (instance mySqlMigrationDialect) indexParts(ctx context.Context, queries sqlSession, table string, relation string) ([]indexPart, error) {
    rows, queryErr := queries.QueryContext(
        ctx,
        "SELECT INDEX_NAME, COLUMN_NAME, NON_UNIQUE FROM information_schema.STATISTICS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ?",
        table,
    )
    if nil != queryErr {
        return nil, exception.NewError("migrate index lookup failed", map[string]any{"table": table}, queryErr)
    }
    defer rows.Close()

    var parts []indexPart
    for rows.Next() {
        var name string
        var column sql.NullString
        var nonUnique int64
        if scanErr := rows.Scan(&name, &column, &nonUnique); nil != scanErr {
            return nil, exception.NewError("migrate index lookup failed", map[string]any{"table": table}, scanErr)
        }

        parts = append(parts, indexPart{name: name, column: column, nonUnique: 0 != nonUnique, primary: "PRIMARY" == name})
    }

    if rowsErr := rows.Err(); nil != rowsErr {
        return nil, exception.NewError("migrate index lookup failed", map[string]any{"table": table}, rowsErr)
    }

    return parts, nil
}

func (instance mySqlMigrationDialect) columnWidthQuery() string {
    return "SELECT DATA_TYPE, CHARACTER_MAXIMUM_LENGTH, CHARACTER_OCTET_LENGTH FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND COLUMN_NAME = ?"
}

/* VARCHAR(n) limits characters and the TEXT family bytes; a seal is ASCII */
func (instance mySqlMigrationDialect) characterWidth(dataType sql.NullString, width sql.NullInt64, octetWidth sql.NullInt64) (int, bool) {
    if false == width.Valid {
        return 0, false
    }

    switch strings.ToLower(dataType.String) {
    case "tinytext", "text", "mediumtext", "longtext":
        if true == octetWidth.Valid {
            return clampWidthToInt(octetWidth.Int64), true
        }
    }

    return clampWidthToInt(width.Int64), true
}

func (instance mySqlMigrationDialect) columnCharsets(ctx context.Context, queries sqlSession, table string) (map[string]string, error) {
    rows, queryErr := queries.QueryContext(
        ctx,
        "SELECT COLUMN_NAME, CHARACTER_SET_NAME FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ?",
        table,
    )
    if nil != queryErr {
        return nil, exception.NewError("migrate column charset lookup failed", map[string]any{"table": table}, queryErr)
    }
    defer rows.Close()

    charsetByColumn := map[string]string{}
    for rows.Next() {
        var column string
        var charset sql.NullString
        if scanErr := rows.Scan(&column, &charset); nil != scanErr {
            return nil, exception.NewError("migrate column charset lookup failed", map[string]any{"table": table}, scanErr)
        }

        charsetByColumn[column] = charset.String
    }

    if rowsErr := rows.Err(); nil != rowsErr {
        return nil, exception.NewError("migrate column charset lookup failed", map[string]any{"table": table}, rowsErr)
    }

    return charsetByColumn, nil
}

func (instance mySqlMigrationDialect) columnBytes(column string, charset string) string {
    return columnBytes(column, charset)
}

func (instance mySqlMigrationDialect) binaryComparison(column string, charset string) string {
    return binaryComparison(column, charset)
}

func (instance mySqlMigrationDialect) byteLength(expression string) string {
    return "LENGTH(" + expression + ")"
}

func (instance mySqlMigrationDialect) sealedLengthWithoutKeyIdQuery(relation string, column string, charset string) string {
    return fmt.Sprintf(
        "SELECT MAX(LENGTH(%s) - LENGTH(SUBSTRING_INDEX(SUBSTRING(%s, ?), ':', 1))) FROM %s WHERE %s LIKE ? OR %s LIKE ?",
        columnBytes(column, charset),
        binaryComparison(column, charset),
        relation,
        binaryComparison(column, charset),
        binaryComparison(column, charset),
    )
}

func (instance mySqlMigrationDialect) judgeIdentifiers(specification TableSpecification) error {
    return nil
}

func (instance mySqlMigrationDialect) judgeConnection(ctx context.Context, queries sqlSession, specification TableSpecification) error {
    return nil
}

func (instance mySqlMigrationDialect) judgeSession(ctx context.Context, migrator *Migrator, specification TableSpecification, mode string) (bool, error) {
    if commitErr := migrator.judgeTheAutocommit(ctx, specification); nil != commitErr {
        return false, commitErr
    }

    switch mode {
    case EncryptDatabaseModeDecrypt:
        return false, migrator.judgeTheDecryptSession(ctx, specification)
    case EncryptDatabaseModeEncrypt:
        return false, migrator.judgeTheEncryptSession(ctx, specification)
    }

    return false, nil
}

func (instance mySqlMigrationDialect) judgeCapacityColumns(ctx context.Context, migrator *Migrator, specification TableSpecification) (capacityMeasurer, error) {
    return instance, nil
}

/* the server converts a string argument from character_set_client to character_set_connection, so a text or binary cursor read back from the key would compare as another value */
func (instance mySqlMigrationDialect) judgePagingKeyType(ctx context.Context, queries sqlSession, specification TableSpecification, databaseTypeName string) error {
    if false == isCharacterOrBinaryDatabaseType(databaseTypeName) {
        return nil
    }

    var clientCharset string
    var connectionCharset string
    if scanErr := scanRow(ctx, queries, "SELECT @@SESSION.character_set_client, @@SESSION.character_set_connection", nil, &clientCharset, &connectionCharset); nil != scanErr {
        return exception.NewError("migrate character set lookup failed", map[string]any{"table": specification.Table}, scanErr)
    }

    if strings.ToLower(clientCharset) == strings.ToLower(connectionCharset) {
        return nil
    }

    return exception.NewError(
        "migrate on mysql refuses the "+strings.ToLower(databaseTypeName)+" paging key "+specification.PrimaryKey+" while character_set_client ("+clientCharset+") differs from character_set_connection ("+connectionCharset+"): the server converts the cursor and the run cannot page by it; align the two in the DSN",
        map[string]any{
            "table":                  specification.Table,
            "primaryKey":             specification.PrimaryKey,
            "characterSetClient":     clientCharset,
            "characterSetConnection": connectionCharset,
            "field":                  "TableSpecification.PrimaryKey",
        },
        nil,
    )
}

func isCharacterOrBinaryDatabaseType(databaseTypeName string) bool {
    switch strings.ToUpper(strings.TrimSpace(databaseTypeName)) {
    case "CHAR", "VARCHAR", "TINYTEXT", "TEXT", "MEDIUMTEXT", "LONGTEXT", "ENUM", "SET", "BINARY", "VARBINARY", "TINYBLOB", "BLOB", "MEDIUMBLOB", "LONGBLOB":
        return true
    default:
        return false
    }
}

func (instance mySqlMigrationDialect) valueArgument(value string) any {
    return value
}

/* a duplicate entry, a bad string, a truncation or a SIGNAL may quote the written value, so only the number and SQLSTATE are kept, still a *mysql.MySQLError */
func (instance mySqlMigrationDialect) withholdQuotedValue(execErr error) (error, bool) {
    return withholdQuotedValue(execErr)
}

func withholdQuotedValue(execErr error) (error, bool) {
    var serverErr *mysql.MySQLError
    if false == errors.As(execErr, &serverErr) {
        return execErr, false
    }

    withheld := &mysql.MySQLError{Number: serverErr.Number, SQLState: serverErr.SQLState, Message: serverMessageWithheld}

    return exception.NewError("the server refused the write", map[string]any{"mysqlErrorNumber": serverErr.Number}, withheld), true
}

/* CAST, since COLLATE utf8mb4_bin fails on a latin1 column and BINARY is deprecated */
func binaryComparison(column string, charset string) string {
    return "CAST(" + columnBytes(column, charset) + " AS BINARY)"
}

func columnBytes(column string, charset string) string {
    if "" == charset || "utf8mb4" == strings.ToLower(charset) || "binary" == strings.ToLower(charset) {
        return quoteIdentifier(column)
    }

    return "CONVERT(" + quoteIdentifier(column) + " USING utf8mb4)"
}

func quoteIdentifier(identifier string) string {
    return "`" + strings.ReplaceAll(identifier, "`", "``") + "`"
}
