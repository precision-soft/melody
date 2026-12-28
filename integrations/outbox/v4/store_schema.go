package outbox

import (
    "context"
    "fmt"
    "hash/fnv"
    "strings"

    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    bun "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect"
)

/* ClaimIndexSuffix names the claim index <table>_claim. */
const ClaimIndexSuffix = "_claim"

/* maximumIndexNameLength is PostgreSQL's identifier limit, one below MySQL's, so one name serves both dialects. */
const maximumIndexNameLength = 63

/* SchemaStatements answers the idempotent statements that create the table and its claim index for the store's dialect, in the order a migration runs them. */
func (instance *Store) SchemaStatements() ([]string, error) {
    indexName := claimIndexName(instance.tableName)

    switch instance.database.Dialect().Name() {
    case dialect.MySQL:
        return []string{
            fmt.Sprintf(
                "CREATE TABLE IF NOT EXISTS `%s` ("+
                    "`id` BIGINT NOT NULL AUTO_INCREMENT, "+
                    "`type_name` VARCHAR(255) NOT NULL, "+
                    "`payload` LONGBLOB NOT NULL, "+
                    "`status` VARCHAR(255) NOT NULL, "+
                    "`attempts` BIGINT NOT NULL, "+
                    "`delivery_attempts` BIGINT NOT NULL, "+
                    "`available_at` DATETIME(6) NOT NULL, "+
                    "`created_at` DATETIME(6) NOT NULL, "+
                    "`sent_at` DATETIME(6), "+
                    "`last_error` VARCHAR(255) CHARACTER SET utf8mb4, "+
                    "`claim_token` VARCHAR(255), "+
                    "`headers` LONGTEXT CHARACTER SET utf8mb4, "+
                    "`transport` VARCHAR(64), "+
                    "PRIMARY KEY (`id`), "+
                    "INDEX `%s` (`transport`, `status`, `id`, `available_at`))",
                instance.tableName,
                indexName,
            ),
        }, nil
    case dialect.PG:
        return []string{
            fmt.Sprintf(
                "CREATE TABLE IF NOT EXISTS \"%s\" ("+
                    "\"id\" BIGSERIAL NOT NULL, "+
                    "\"type_name\" VARCHAR NOT NULL, "+
                    "\"payload\" BYTEA NOT NULL, "+
                    "\"status\" VARCHAR NOT NULL, "+
                    "\"attempts\" BIGINT NOT NULL, "+
                    "\"delivery_attempts\" BIGINT NOT NULL, "+
                    "\"available_at\" TIMESTAMPTZ NOT NULL, "+
                    "\"created_at\" TIMESTAMPTZ NOT NULL, "+
                    "\"sent_at\" TIMESTAMPTZ, "+
                    "\"last_error\" VARCHAR, "+
                    "\"claim_token\" VARCHAR, "+
                    "\"headers\" TEXT, "+
                    "\"transport\" VARCHAR(64), "+
                    "PRIMARY KEY (\"id\"))",
                instance.tableName,
            ),
            fmt.Sprintf(
                "CREATE INDEX IF NOT EXISTS \"%s\" ON \"%s\" (\"transport\", \"status\", \"id\", \"available_at\")",
                indexName,
                instance.tableName,
            ),
        }, nil
    default:
        return nil, exception.NewError(
            "outbox schema statements exist for mysql and postgresql only",
            exceptioncontract.Context{"dialect": instance.database.Dialect().Name().String()},
            nil,
        )
    }
}

/* a name past the limit is cut and ended by the table name's hash, so two long names never collide */
func claimIndexName(tableName string) string {
    indexName := tableName + ClaimIndexSuffix
    if len(indexName) <= maximumIndexNameLength {
        return indexName
    }

    hash := fnv.New32a()
    _, _ = hash.Write([]byte(tableName))
    hashSuffix := fmt.Sprintf("_%08x", hash.Sum32())

    return tableName[:maximumIndexNameLength-len(ClaimIndexSuffix)-len(hashSuffix)] + hashSuffix + ClaimIndexSuffix
}

/* IF NOT EXISTS races on PostgreSQL, so the statements run in one transaction under an advisory lock named after the table */
func (instance *Store) ensurePgsqlSchema(ctx context.Context, statements []string, indexName string) error {
    schemaErr := instance.database.RunInTx(ctx, nil, func(ctx context.Context, transaction bun.Tx) error {
        if _, lockErr := transaction.ExecContext(ctx, "SELECT pg_advisory_xact_lock(?)", schemaAdvisoryLockKey(instance.tableName)); nil != lockErr {
            return lockErr
        }

        for _, statement := range statements {
            if _, execErr := transaction.ExecContext(ctx, statement); nil != execErr {
                return execErr
            }
        }

        return nil
    })

    /* a creation that took no lock, a migration of another tool, may still win the race: its index is read back and accepted */
    if nil != schemaErr {
        if columns, _ := instance.claimIndexColumns(ctx, indexName); "" != columns {
            return nil
        }
    }

    return schemaErr
}

var fourthMajorColumns = []string{"sent_at", "headers", "transport"}

const thirdMajorTableUpgradeSection = "UPGRADE.md: Outbox: the third major's table, altered in one pass"

/* called only once the failing statement gave its connection back: the column read takes one from the pool */
func (instance *Store) withSchemaDefect(ctx context.Context, failure error) error {
    missingColumns, readErr := instance.missingFourthMajorColumns(ctx)
    if nil != readErr || 0 == len(missingColumns) {
        return failure
    }

    return exception.NewError(
        "the outbox table lacks the columns the fourth major writes; alter it before the deploy",
        exceptioncontract.Context{
            "table":          instance.tableName,
            "missingColumns": missingColumns,
            "remedy":         thirdMajorTableUpgradeSection,
        },
        failure,
    )
}

/* the insert runs inside the caller's transaction, which may hold the pool's last connection, so the column comes from the database's own error */
func (instance *Store) withNamedColumnDefect(failure error) error {
    failureText := failure.Error()
    for _, columnName := range fourthMajorColumns {
        mysqlUnknown := strings.Contains(failureText, "Unknown column '"+columnName+"'")
        pgsqlUnknown := strings.Contains(failureText, "column \""+columnName+"\"") && strings.Contains(failureText, "does not exist")
        if false == mysqlUnknown && false == pgsqlUnknown {
            continue
        }

        return exception.NewError(
            "the outbox table lacks the columns the fourth major writes; alter it before the deploy",
            exceptioncontract.Context{
                "table":          instance.tableName,
                "missingColumns": []string{columnName},
                "remedy":         thirdMajorTableUpgradeSection,
            },
            failure,
        )
    }

    return failure
}

/* a table that does not exist lacks nothing: its failure is another one */
func (instance *Store) missingFourthMajorColumns(ctx context.Context) ([]string, error) {
    schemaFunction := "DATABASE()"
    if dialect.PG == instance.database.Dialect().Name() {
        schemaFunction = "current_schema()"
    }

    rows, queryErr := instance.database.QueryContext(ctx, "SELECT column_name FROM information_schema.columns WHERE table_schema = "+schemaFunction+" AND table_name = ?", instance.tableName)
    if nil != queryErr {
        return nil, queryErr
    }

    defer rows.Close()

    present := map[string]bool{}
    for rows.Next() {
        var columnName string
        if scanErr := rows.Scan(&columnName); nil != scanErr {
            return nil, scanErr
        }

        present[strings.ToLower(columnName)] = true
    }

    if rowsErr := rows.Err(); nil != rowsErr {
        return nil, rowsErr
    }

    if 0 == len(present) {
        return nil, nil
    }

    missingColumns := make([]string, 0, len(fourthMajorColumns))
    for _, columnName := range fourthMajorColumns {
        if false == present[columnName] {
            missingColumns = append(missingColumns, columnName)
        }
    }

    return missingColumns, nil
}

func schemaAdvisoryLockKey(tableName string) int64 {
    hash := fnv.New64a()
    _, _ = hash.Write([]byte("melody:outbox:schema:" + tableName))

    return int64(hash.Sum64())
}
