package transactioncontext

import (
    "context"
    "database/sql"
    "sync/atomic"

    "github.com/uptrace/bun"
)

type bindingKey struct{}

/* Binding is a handle carried by a context. Origin is the database a unit of work began the transaction on, nil for a handle the caller bound by hand; Pool is the connection pool a transaction runs on, by hand or not, nil for a handle that is not a transaction, and the identity a database is recognised by; Options are the transaction's own, read by a joining call; Outer is the binding the context carried before, so a unit of a second database keeps the first one's transaction reachable; Ended is set once the unit that bound the transaction has committed or rolled back. */
type Binding struct {
    Handle  bun.IDB
    Origin  *bun.DB
    Pool    *sql.DB
    Options sql.TxOptions
    Outer   *Binding
    Ended   atomic.Bool
}

func With(ctx context.Context, binding *Binding) context.Context {
    if outer, isBound := From(ctx); true == isBound {
        binding.Outer = outer
    }

    return context.WithValue(ctx, bindingKey{}, binding)
}

func From(ctx context.Context) (*Binding, bool) {
    binding, isBound := ctx.Value(bindingKey{}).(*Binding)
    if false == isBound || nil == binding || nil == binding.Handle {
        return nil, false
    }

    return binding, true
}

/* PoolOf answers the connection pool of a transaction handle, an Executor's handle over one included, nil for a handle that is not a transaction */
func PoolOf(handle bun.IDB) *sql.DB {
    transaction, isTransaction := transactionOfHandle(handle)
    if false == isTransaction {
        return nil
    }

    database := transaction.NewSelect().DB()
    if nil == database {
        return nil
    }

    return database.DB
}

/* TransactionOf answers the transaction a context carries for database, recognised by its connection pool, so a clone such as WithNamedArg's and a second *bun.DB over the same *sql.DB find it; one begun on another pool is not answered, so a second database keeps its own connection */
func TransactionOf(ctx context.Context, database *bun.DB) (*Binding, bool) {
    binding, isBound := From(ctx)
    if false == isBound {
        return nil, false
    }

    for ; nil != binding; binding = binding.Outer {
        if nil != binding.Pool && database.DB == binding.Pool {
            return binding, true
        }
    }

    return nil, false
}

/* BoundByHand answers whether any binding of the context's chain was made by the caller rather than by a unit of work */
func BoundByHand(ctx context.Context) bool {
    binding, isBound := From(ctx)
    if false == isBound {
        return false
    }

    for ; nil != binding; binding = binding.Outer {
        if nil == binding.Origin {
            return true
        }
    }

    return false
}
