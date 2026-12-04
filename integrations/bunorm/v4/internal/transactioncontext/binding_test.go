package transactioncontext

import (
    "context"
    "database/sql"
    "database/sql/driver"
    "errors"
    "testing"

    "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect/mysqldialect"
)

type refusingConnector struct{}

func (instance refusingConnector) Connect(context.Context) (driver.Conn, error) {
    return nil, errors.New("the refusing connector opens no connection")
}

func (instance refusingConnector) Driver() driver.Driver {
    return nil
}

func newPooledDatabase() *bun.DB {
    return bun.NewDB(sql.OpenDB(refusingConnector{}), mysqldialect.New())
}

func TestTransactionOf_FindsTheDatabasesTransactionBehindAnotherDatabasesOne(t *testing.T) {
    first := newPooledDatabase()
    second := newPooledDatabase()
    unbound := newPooledDatabase()

    ctx := With(context.Background(), &Binding{Handle: first, Origin: first, Pool: first.DB})
    ctx = With(ctx, &Binding{Handle: second, Origin: second, Pool: second.DB})

    if binding, isBound := TransactionOf(ctx, first); false == isBound || first != binding.Handle {
        t.Fatalf("expected the first database's binding behind the second's")
    }

    if binding, isBound := From(ctx); false == isBound || second != binding.Handle {
        t.Fatalf("expected the innermost binding")
    }

    if _, isBound := TransactionOf(ctx, unbound); true == isBound {
        t.Fatalf("expected no binding for a database without a transaction")
    }

    handBound := With(context.Background(), &Binding{Handle: first})
    if _, isBound := TransactionOf(handBound, first); true == isBound {
        t.Fatalf("expected a hand-made binding to name no transaction of a database")
    }

    if _, isBound := From(With(context.Background(), &Binding{})); true == isBound {
        t.Fatalf("expected a binding without a handle to read as none")
    }
}

func TestTransactionOf_RecognisesADatabaseByItsConnectionPool(t *testing.T) {
    database := newPooledDatabase()
    ctx := With(context.Background(), &Binding{Handle: database, Origin: database, Pool: database.DB})

    clone := database.WithNamedArg("tenant", 7)
    if clone == database || clone.DB != database.DB {
        t.Fatalf("expected WithNamedArg to answer another *bun.DB over the same *sql.DB")
    }

    if binding, isBound := TransactionOf(ctx, clone); false == isBound || database != binding.Handle {
        t.Fatalf("expected the clone to find the database's transaction")
    }

    twin := bun.NewDB(database.DB, mysqldialect.New())
    if binding, isBound := TransactionOf(ctx, twin); false == isBound || database != binding.Handle {
        t.Fatalf("expected a second *bun.DB over the same pool to find the transaction")
    }
}

func TestBoundByHand_WalksTheWholeChain(t *testing.T) {
    database := newPooledDatabase()
    other := newPooledDatabase()

    handBound := With(context.Background(), &Binding{Handle: database})
    ctx := With(handBound, &Binding{Handle: other, Origin: other, Pool: other.DB})

    if false == BoundByHand(ctx) {
        t.Fatalf("expected a hand-made binding behind a unit's one to be found")
    }

    if true == BoundByHand(With(context.Background(), &Binding{Handle: other, Origin: other, Pool: other.DB})) {
        t.Fatalf("expected a unit's binding alone not to read as bound by hand")
    }
}
