package bunorm

import (
    "database/sql"
    "errors"

    "github.com/uptrace/bun"

    "github.com/precision-soft/melody/integrations/bunorm/v4/internal/transactioncontext"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
)

/* TransactionOptions is what a unit of work asks of its transaction; the zero value is the driver's default. */
type TransactionOptions struct {
    Isolation sql.IsolationLevel
    ReadOnly  bool
}

/* RunInTransaction runs unitOfWork in a transaction begun on database under the runtime's context, the transaction carried by the runtime the unit receives: it commits when the unit answers nil and rolls back on an error or a panic, the panic raised again after the rollback and a failed rollback joined to the unit's error. A database is recognised by its connection pool, the *sql.DB under it, so a clone such as WithNamedArg's, a second *bun.DB over the same pool and a transaction bound by hand through audit.WithDatabase are the same database. Under a runtime that already carries a transaction of the same database the call joins it, with no begin and no commit, the outer call deciding; a joined call asking another isolation, or read-only of a writable transaction, is refused, unless the transaction was bound by hand, whose options are not known. A transaction of another database is not joined: this one begins its own. A runtime kept past the unit that bound it refuses a new unit with ErrUnitOfWorkEnded; a transaction bound by hand has no unit to mark it ended, so a call under it after its commit or rollback joins and every statement fails with sql.ErrTxDone. */
func RunInTransaction(
    runtimeInstance containercontract.Runtime,
    database *bun.DB,
    options TransactionOptions,
    unitOfWork func(transactionRuntime containercontract.Runtime) error,
) (runErr error) {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "bunorm.RunInTransaction"); nil != nilErr {
        return nilErr
    }

    if nil == database {
        return exception.NewError("bunorm transaction database is nil", map[string]any{"argument": "database"}, nil)
    }

    if nil == unitOfWork {
        return exception.NewError("bunorm transaction unit of work is nil", map[string]any{"argument": "unitOfWork"}, nil)
    }

    ctx := runtimeInstance.Context()

    if outer, isJoined := transactioncontext.TransactionOf(ctx, database); true == isJoined {
        if true == outer.Ended.Load() {
            return exception.NewError("bunorm transaction refused under a runtime kept past its unit", nil, ErrUnitOfWorkEnded)
        }

        /* a transaction bound by hand carries no options the call could be judged against, so its binder decides */
        if nil != outer.Origin {
            if refusal := refuseJoinedOptions(outer.Options, options); nil != refusal {
                return refusal
            }
        }

        return unitOfWork(runtimeInstance)
    }

    transactionOptions := sql.TxOptions{Isolation: options.Isolation, ReadOnly: options.ReadOnly}

    transaction, beginErr := database.BeginTx(ctx, &transactionOptions)
    if nil != beginErr {
        return exception.NewError("bunorm transaction could not begin", nil, beginErr)
    }

    binding := &transactioncontext.Binding{Handle: transaction, Origin: database, Pool: database.DB, Options: transactionOptions}
    transactionRuntime := runtime.WithContext(runtimeInstance, transactioncontext.With(ctx, binding))

    defer binding.Ended.Store(true)

    finished := false
    defer func() {
        if true == finished {
            return
        }

        recovered := recover()

        rollbackErr := transaction.Rollback()
        if nil != rollbackErr && false == errors.Is(rollbackErr, sql.ErrTxDone) {
            runErr = errors.Join(runErr, exception.NewError("bunorm transaction could not roll back", nil, rollbackErr))
        }

        if nil != recovered {
            /* the original value, so a recover upstream reads it by type */
            panic(recovered)
        }
    }()

    if unitErr := unitOfWork(transactionRuntime); nil != unitErr {
        return unitErr
    }

    finished = true

    if commitErr := transaction.Commit(); nil != commitErr {
        return exception.NewError("bunorm transaction could not commit", nil, commitErr)
    }

    return nil
}

func refuseJoinedOptions(outer sql.TxOptions, asked TransactionOptions) error {
    if sql.LevelDefault != asked.Isolation && outer.Isolation != asked.Isolation {
        return exception.NewError(
            "bunorm transaction joined asks another isolation than the transaction it joins",
            map[string]any{"field": "TransactionOptions.Isolation", "isolation": asked.Isolation.String(), "joinedIsolation": outer.Isolation.String()},
            nil,
        )
    }

    if true == asked.ReadOnly && false == outer.ReadOnly {
        return exception.NewError(
            "bunorm transaction joined asks read-only of a writable transaction",
            map[string]any{"field": "TransactionOptions.ReadOnly"},
            nil,
        )
    }

    return nil
}

/* Executor answers the transaction the runtime carries for database, else database itself: what a repository queries through, so a call inside a unit of work rides the unit's connection instead of waiting on the pool for a second one. For another *bun.DB over the transaction's pool, a hand-bound transaction's included, it answers a handle whose queries that database builds and runs on the transaction: its named arguments apply to every query and its query hooks to the builders and ExecContext, raw QueryContext and QueryRowContext firing no hook of either database, and its BeginTx and RunInTx are refused, a nested unit being RunInTransaction. Under a runtime kept past its unit it still answers the ended transaction, so every statement fails with sql.ErrTxDone. */
func Executor(runtimeInstance containercontract.Runtime, database *bun.DB) bun.IDB {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "bunorm.Executor"); nil != nilErr {
        exception.Panic(exception.FromError(nilErr))
    }

    if nil == database {
        exception.Panic(exception.NewError("bunorm executor database is nil", map[string]any{"argument": "database"}, nil))
    }

    bound, isBound := transactioncontext.TransactionOf(runtimeInstance.Context(), database)
    if false == isBound {
        return database
    }

    return transactioncontext.ExecutorFor(bound, database)
}
