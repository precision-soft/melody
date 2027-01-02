package audit

import (
    "context"
    "encoding/json"
    "time"

    "github.com/precision-soft/melody/integrations/bunorm/v4/internal/transactioncontext"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/uptrace/bun"
)

const DefaultTransactionTable = "melody_audit_transaction"

type Transaction struct {
    bun.BaseModel `bun:"table:melody_audit_transaction,alias:melody_audit_transaction"`

    Id        int64     `bun:"id,pk,autoincrement"`
    Actor     string    `bun:"actor"`
    Extras    string    `bun:"extras,type:text"`
    CreatedAt time.Time `bun:"created_at,notnull"`
}

/* Extras is a LONGTEXT on MySQL, since a TEXT holds 65,535 bytes and a strict server refuses a longer extras json */
type mysqlTransactionSchema struct {
    bun.BaseModel `bun:"table:melody_audit_transaction,alias:melody_audit_transaction"`

    Id        int64     `bun:"id,pk,autoincrement"`
    Actor     string    `bun:"actor"`
    Extras    string    `bun:"extras,type:longtext"`
    CreatedAt time.Time `bun:"created_at,notnull"`
}

type transactionContextKey struct{}

func transactionIdFromContext(ctx context.Context) int64 {
    id, _ := ctx.Value(transactionContextKey{}).(int64)

    return id
}

/* TransactionOptions is what one audit transaction records beside its id. */
type TransactionOptions struct {
    /* Actor is who the transaction is recorded for; left out, the row's actor is empty. */
    Actor string
    /* Extras are encoded as JSON into the row; nil or empty records none. */
    Extras map[string]any
}

/* TransactionResult is the runtime an audited operation records under and the id of the transaction row it wrote, the id the entries recorded under that runtime carry. */
type TransactionResult struct {
    Runtime       containercontract.Runtime
    TransactionId int64
}

/* BeginTransaction answers the runtime an audited operation records under, the caller's re-based over a context carrying the transaction id; it writes to DefaultTransactionTable, and Registry.BeginTransaction to the registry's RegistryConfig.TransactionTable. */
func BeginTransaction(runtimeInstance containercontract.Runtime, database *bun.DB, options TransactionOptions) (TransactionResult, error) {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "audit.BeginTransaction"); nil != nilErr {
        return TransactionResult{Runtime: runtimeInstance}, nilErr
    }

    return beginTransaction(runtimeInstance, database, DefaultTransactionTable, options)
}

/* BeginTransaction is the package's BeginTransaction writing to the registry's transaction table. */
func (instance *Registry) BeginTransaction(runtimeInstance containercontract.Runtime, database *bun.DB, options TransactionOptions) (TransactionResult, error) {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "audit.Registry.BeginTransaction"); nil != nilErr {
        return TransactionResult{Runtime: runtimeInstance}, nilErr
    }

    return beginTransaction(runtimeInstance, database, instance.transactionTable, options)
}

/* a handle bound by hand that is not a transaction is written through without reading the database */
func resolvesWithoutADatabase(ctx context.Context) bool {
    bound, isBound := transactioncontext.From(ctx)
    if false == isBound {
        return false
    }

    for ; nil != bound; bound = bound.Outer {
        if nil != bound.Pool {
            return false
        }
    }

    return true
}

func beginTransaction(runtimeInstance containercontract.Runtime, database *bun.DB, table string, options TransactionOptions) (TransactionResult, error) {
    ctx := runtimeInstance.Context()

    encodedExtras := ""
    if 0 != len(options.Extras) {
        payload, marshalErr := json.Marshal(options.Extras)
        if nil != marshalErr {
            return TransactionResult{Runtime: runtimeInstance}, exception.NewError("could not encode audit transaction extras", nil, marshalErr)
        }
        encodedExtras = string(payload)
    }

    if nil == database && false == resolvesWithoutADatabase(ctx) {
        return TransactionResult{Runtime: runtimeInstance}, exception.NewError("audit transaction database is nil", map[string]any{"argument": "database"}, nil)
    }

    transaction := Transaction{
        Actor:     options.Actor,
        Extras:    encodedExtras,
        CreatedAt: time.Now(),
    }

    if _, insertErr := databaseFromContext(ctx, database).NewInsert().Model(&transaction).ModelTableExpr(table).Exec(ctx); nil != insertErr {
        return TransactionResult{Runtime: runtimeInstance}, exception.NewError("could not open the audit transaction", map[string]any{"table": table}, insertErr)
    }

    return TransactionResult{
        Runtime:       runtime.WithContext(runtimeInstance, context.WithValue(ctx, transactionContextKey{}, transaction.Id)),
        TransactionId: transaction.Id,
    }, nil
}
