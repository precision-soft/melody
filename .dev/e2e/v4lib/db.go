package main

import (
    "database/sql"

    "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect/pgdialect"
    "github.com/uptrace/bun/driver/pgdriver"
)

/* openPostgres opens the harness's own connection, a bare pgdriver connector beside whatever the module under test opens */
func openPostgres(dsn string) *bun.DB {
    return bun.NewDB(sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn))), pgdialect.New())
}
