package outbox

import (
    "context"
    "fmt"
    "hash/fnv"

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
                    "`last_error` VARCHAR(255), "+
                    "`claim_token` VARCHAR(255), "+
                    "`headers` LONGTEXT, "+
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

func schemaAdvisoryLockKey(tableName string) int64 {
    hash := fnv.New64a()
    _, _ = hash.Write([]byte("melody:outbox:schema:" + tableName))

    return int64(hash.Sum64())
}
