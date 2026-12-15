package encrypt

import (
    "context"
    "database/sql"

    "github.com/precision-soft/melody/v4/exception"
    "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect"
)

type migrationDialect interface {
    session(queries sqlSession) sqlSession
    quoteIdentifier(identifier string) string
    resolveRelation(ctx context.Context, queries sqlSession, table string) (string, error)
    relationArgument(table string, relation string) string
    tableColumnsQuery() string
    indexParts(ctx context.Context, queries sqlSession, table string, relation string) ([]indexPart, error)
    columnCharsets(ctx context.Context, queries sqlSession, table string) (map[string]string, error)
    binaryComparison(column string, charset string) string
    judgeIdentifiers(specification TableSpecification) error
    judgeConnection(ctx context.Context, queries sqlSession, specification TableSpecification) error
    judgeSession(ctx context.Context, migrator *Migrator, specification TableSpecification, mode string) (bool, error)
    judgeCapacityColumns(ctx context.Context, migrator *Migrator, specification TableSpecification) (capacityMeasurer, error)
    judgePagingKeyType(ctx context.Context, queries sqlSession, specification TableSpecification, databaseTypeName string) error
    valueArgument(value string) any
    withholdQuotedValue(execErr error) (error, bool)
}

type capacityMeasurer interface {
    columnWidthQuery() string
    characterWidth(dataType sql.NullString, width sql.NullInt64, octetWidth sql.NullInt64) (int, bool)
    columnBytes(column string, charset string) string
    byteLength(expression string) string
    sealedLengthWithoutKeyIdQuery(relation string, column string, charset string) string
}

type indexPart struct {
    name      string
    column    sql.NullString
    nonUnique bool
    primary   bool
}

func isSupportedMigrationDialect(name dialect.Name) bool {
    return dialect.MySQL == name || dialect.PG == name
}

func migrationDialectOf(database *bun.DB) migrationDialect {
    if dialect.PG == database.Dialect().Name() {
        return pgSqlMigrationDialect{}
    }

    return mySqlMigrationDialect{}
}

func (instance *Migrator) migrationDialect() migrationDialect {
    return migrationDialectOf(instance.database)
}

/* relationOf answers the table as the statements name it: the relation the judge resolved, else the quoted name */
func (instance *Migrator) relationOf(table string) string {
    if "" != instance.relation {
        return instance.relation
    }

    return instance.migrationDialect().quoteIdentifier(table)
}

func refuseUnsupportedMigrationDialect(database *bun.DB, message string, refusalContext map[string]any) {
    if nil == database || true == isSupportedMigrationDialect(database.Dialect().Name()) {
        return
    }

    refusalContext["dialect"] = database.Dialect().Name().String()
    exception.Panic(exception.NewError(message, refusalContext, nil))
}
