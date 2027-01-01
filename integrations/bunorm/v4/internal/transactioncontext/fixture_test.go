package transactioncontext

import (
    "database/sql"

    "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect/mysqldialect"
)

func newPooledDatabase() *bun.DB {
    return bun.NewDB(sql.OpenDB(refusingConnector{}), mysqldialect.New())
}
