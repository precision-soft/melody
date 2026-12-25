package main

import (
    "context"
    "database/sql"
    "errors"
    "time"

    melodybunorm "github.com/precision-soft/melody/integrations/bunorm/v4"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect/pgdialect"
    "github.com/uptrace/bun/driver/pgdriver"
)

func openPostgres(dsn string) *bun.DB {
    return bun.NewDB(sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn))), pgdialect.New())
}

type unitOfWorkRow struct {
    bun.BaseModel `bun:"table:e2e_v4_unit_of_work"`

    Id   int64  `bun:"id,pk,autoincrement"`
    Name string `bun:"name"`
}

func runUnitOfWorkCheck(dsn string) {
    database := openPostgres(dsn)
    defer database.Close()

    database.SetMaxOpenConns(1)

    ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
    defer cancel()

    if _, dropErr := database.NewDropTable().Model((*unitOfWorkRow)(nil)).IfExists().Exec(ctx); nil != dropErr {
        fail("v4 unit of work: drop the probe table: %v", dropErr)
    }
    if _, createErr := database.NewCreateTable().Model((*unitOfWorkRow)(nil)).Exec(ctx); nil != createErr {
        fail("v4 unit of work: create the probe table: %v", createErr)
    }
    defer func() {
        _, _ = database.NewDropTable().Model((*unitOfWorkRow)(nil)).IfExists().Exec(context.Background())
    }()

    insert := func(runtimeInstance containercontract.Runtime, name string) error {
        _, insertErr := melodybunorm.Executor(runtimeInstance, database).NewInsert().Model(&unitOfWorkRow{Name: name}).Exec(runtimeInstance.Context())

        return insertErr
    }

    count := func(name string) int {
        counted, countErr := database.NewSelect().Model((*unitOfWorkRow)(nil)).Where("name = ?", name).Count(ctx)
        if nil != countErr {
            fail("v4 unit of work: count %s: %v", name, countErr)
        }

        return counted
    }

    runtimeInstance := runtime.WithContext(newRuntime(), ctx)

    unitErr := errors.New("the unit refused")
    failedErr := melodybunorm.RunInTransaction(runtimeInstance, database, melodybunorm.TransactionOptions{}, func(transactionRuntime containercontract.Runtime) error {
        if insertErr := insert(transactionRuntime, "failed"); nil != insertErr {
            return insertErr
        }

        return melodybunorm.RunInTransaction(transactionRuntime, database, melodybunorm.TransactionOptions{}, func(nestedRuntime containercontract.Runtime) error {
            if insertErr := insert(nestedRuntime, "failed"); nil != insertErr {
                return insertErr
            }

            return unitErr
        })
    })
    if unitErr != failedErr || 0 != count("failed") {
        fail("v4 unit of work: a failed unit answered %v and left %d rows, wanted its own error and none", failedErr, count("failed"))
    }
    pass("v4 unit of work: a failed nested unit on a pool of one connection left no row")

    committedErr := melodybunorm.RunInTransaction(runtimeInstance, database, melodybunorm.TransactionOptions{}, func(transactionRuntime containercontract.Runtime) error {
        if insertErr := insert(transactionRuntime, "committed"); nil != insertErr {
            return insertErr
        }

        return melodybunorm.RunInTransaction(transactionRuntime, database, melodybunorm.TransactionOptions{}, func(nestedRuntime containercontract.Runtime) error {
            return insert(nestedRuntime, "committed")
        })
    })
    if nil != committedErr || 2 != count("committed") {
        fail("v4 unit of work: a committed unit answered %v with %d rows, wanted both", committedErr, count("committed"))
    }
    pass("v4 unit of work: the outer unit committed the nested one's row with its own, on the same connection")
}
