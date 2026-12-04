package transactioncontext

import (
    "context"
    "database/sql"

    "github.com/uptrace/bun"
    "github.com/uptrace/bun/schema"

    "github.com/precision-soft/melody/v4/exception"
)

/* ExecutorFor answers what database queries through under binding: the bound handle when database began its transaction, a JoinedDatabase over that transaction for another *bun.DB of its pool, and the bound handle as is when it is not a transaction */
func ExecutorFor(binding *Binding, database *bun.DB) bun.IDB {
    transaction, isTransaction := transactionOfHandle(binding.Handle)
    if false == isTransaction {
        return binding.Handle
    }

    joined, isJoined := binding.Handle.(*JoinedDatabase)

    if database == transaction.NewSelect().DB() {
        if true == isJoined {
            return transaction
        }

        return binding.Handle
    }

    if true == isJoined && database == joined.database {
        return joined
    }

    return &JoinedDatabase{database: database, transaction: transaction}
}

func transactionOfHandle(handle bun.IDB) (bun.Tx, bool) {
    switch transaction := handle.(type) {
    case bun.Tx:
        return transaction, nil != transaction.Tx
    case *bun.Tx:
        if nil == transaction || nil == transaction.Tx {
            return bun.Tx{}, false
        }

        return *transaction, true
    case *JoinedDatabase:
        return transaction.transaction, true
    }

    return bun.Tx{}, false
}

/* JoinedDatabase builds its queries through database, so its named arguments apply to every query and its query hooks to the builders and ExecContext, and runs them on the transaction of the same pool; it opens no transaction of its own */
type JoinedDatabase struct {
    database    *bun.DB
    transaction bun.Tx
}

/* QueryContext runs on the *sql.Tx under the transaction, so no query hook of either database fires */
func (instance *JoinedDatabase) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
    return instance.transaction.Tx.QueryContext(ctx, instance.database.QueryGen().FormatQuery(query, args...))
}

func (instance *JoinedDatabase) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
    return instance.database.NewRaw(query, args...).Conn(instance.transaction).Exec(ctx)
}

/* QueryRowContext runs on the *sql.Tx under the transaction, so no query hook of either database fires */
func (instance *JoinedDatabase) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
    return instance.transaction.Tx.QueryRowContext(ctx, instance.database.QueryGen().FormatQuery(query, args...))
}

func (instance *JoinedDatabase) Dialect() schema.Dialect {
    return instance.database.Dialect()
}

func (instance *JoinedDatabase) NewValues(model any) *bun.ValuesQuery {
    return instance.database.NewValues(model).Conn(instance.transaction)
}

func (instance *JoinedDatabase) NewSelect() *bun.SelectQuery {
    return instance.database.NewSelect().Conn(instance.transaction)
}

func (instance *JoinedDatabase) NewInsert() *bun.InsertQuery {
    return instance.database.NewInsert().Conn(instance.transaction)
}

func (instance *JoinedDatabase) NewUpdate() *bun.UpdateQuery {
    return instance.database.NewUpdate().Conn(instance.transaction)
}

func (instance *JoinedDatabase) NewDelete() *bun.DeleteQuery {
    return instance.database.NewDelete().Conn(instance.transaction)
}

func (instance *JoinedDatabase) NewMerge() *bun.MergeQuery {
    return instance.database.NewMerge().Conn(instance.transaction)
}

func (instance *JoinedDatabase) NewRaw(query string, args ...any) *bun.RawQuery {
    return instance.database.NewRaw(query, args...).Conn(instance.transaction)
}

func (instance *JoinedDatabase) NewCreateTable() *bun.CreateTableQuery {
    return instance.database.NewCreateTable().Conn(instance.transaction)
}

func (instance *JoinedDatabase) NewDropTable() *bun.DropTableQuery {
    return instance.database.NewDropTable().Conn(instance.transaction)
}

func (instance *JoinedDatabase) NewCreateIndex() *bun.CreateIndexQuery {
    return instance.database.NewCreateIndex().Conn(instance.transaction)
}

func (instance *JoinedDatabase) NewDropIndex() *bun.DropIndexQuery {
    return instance.database.NewDropIndex().Conn(instance.transaction)
}

func (instance *JoinedDatabase) NewTruncateTable() *bun.TruncateTableQuery {
    return instance.database.NewTruncateTable().Conn(instance.transaction)
}

func (instance *JoinedDatabase) NewAddColumn() *bun.AddColumnQuery {
    return instance.database.NewAddColumn().Conn(instance.transaction)
}

func (instance *JoinedDatabase) NewDropColumn() *bun.DropColumnQuery {
    return instance.database.NewDropColumn().Conn(instance.transaction)
}

/* BeginTx is refused: a bun.Tx is built by the database it was begun on, so a savepoint handed out here would drop this database's named arguments and hooks */
func (instance *JoinedDatabase) BeginTx(context.Context, *sql.TxOptions) (bun.Tx, error) {
    return bun.Tx{}, refuseNestedTransaction("BeginTx")
}

/* RunInTx is refused for the reason BeginTx is, the callback not run; a nested unit is bunorm.RunInTransaction under the unit's runtime, which joins it */
func (instance *JoinedDatabase) RunInTx(context.Context, *sql.TxOptions, func(ctx context.Context, transaction bun.Tx) error) error {
    return refuseNestedTransaction("RunInTx")
}

func refuseNestedTransaction(method string) error {
    return exception.NewError(
        "bunorm transaction refused on a database joined to a unit of work: a nested unit is bunorm.RunInTransaction under the unit's runtime",
        map[string]any{"method": method},
        nil,
    )
}
