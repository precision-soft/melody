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

/* RunInTransaction runs unitOfWork in a transaction carried by its runtime, joining one of the same database; see the README. */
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

        if unitErr := unitOfWork(runtimeInstance); false == exception.IsNil(unitErr) {
            return unitErr
        }

        return nil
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

    if unitErr := unitOfWork(transactionRuntime); false == exception.IsNil(unitErr) {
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

/* Executor answers the transaction the runtime carries for database, else database itself. */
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
