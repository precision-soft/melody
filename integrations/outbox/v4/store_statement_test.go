package outbox

import (
    "context"
    "errors"
    "strings"
    "sync"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/uptrace/bun"
)

type statementIdsHook struct {
    mutex   sync.Mutex
    largest int
}

func (instance *statementIdsHook) BeforeQuery(ctx context.Context, event *bun.QueryEvent) context.Context {
    return ctx
}

func (instance *statementIdsHook) AfterQuery(_ context.Context, event *bun.QueryEvent) {
    _, list, hasList := strings.Cut(event.Query, "id IN (")
    if false == hasList {
        return
    }

    list, _, _ = strings.Cut(list, ")")

    instance.mutex.Lock()
    defer instance.mutex.Unlock()
    instance.largest = max(instance.largest, 1+strings.Count(list, ","))
}

func (instance *statementIdsHook) take() int {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    largest := instance.largest
    instance.largest = 0

    return largest
}

func insertRows(t *testing.T, store *Store, count int, status string, sentAt time.Time) {
    t.Helper()

    due := time.Now().UTC().Add(-time.Hour)
    for 0 < count {
        rows := make([]Message, min(count, 4000))
        for index := range rows {
            rows[index] = Message{TypeName: "string", Payload: []byte("p"), Status: status, AvailableAt: due, CreatedAt: due, SentAt: sentAt}
        }

        if _, insertErr := store.database.NewInsert().Model(&rows).ModelTableExpr(bareTableExpression, store.table).ExcludeColumn("id").Exec(t.Context()); nil != insertErr {
            t.Fatalf("insert %s rows: %v", status, insertErr)
        }

        count -= len(rows)
    }
}

func TestStore_NoStatementNamesMoreIdsThanItsBound(t *testing.T) {
    stores := map[string]func(t *testing.T) *Store{"mysql": outboxMysqlTestStore, "pgsql": outboxTestStore}

    for name, storeOf := range stores {
        t.Run(name, func(t *testing.T) {
            store := storeOf(t)
            hook := &statementIdsHook{}
            store.database.AddQueryHook(hook)
            runtimeInstance := outboxTestRuntime(t.Context())
            total := maximumStatementIds + 1
            insertRows(t, store, total, StatusPending, time.Time{})

            requireBounded := func(step string, touched int, stepErr error) {
                t.Helper()

                if largest := hook.take(); nil != stepErr || total != touched || maximumStatementIds != largest {
                    t.Fatalf("%s: expected %d rows in statements of %d ids, got %d rows, %d ids and %v", step, total, maximumStatementIds, touched, largest, stepErr)
                }
            }

            claimed, claimErr := store.ClaimDueMessages(runtimeInstance, ClaimOptions{Limit: bound.Of(total), Visibility: bound.Of(time.Hour)})
            requireBounded("claim", len(claimed), claimErr)

            ids := make([]int64, 0, total)
            for _, pending := range claimed {
                ids = append(ids, pending.Id)
            }

            released, releaseErr := store.ReleaseClaims(runtimeInstance, ids, claimed[0].ClaimToken, ReleaseClaimsOptions{})
            requireBounded("release", released, releaseErr)

            setStatus := func(status string) {
                t.Helper()

                if _, updateErr := store.database.NewUpdate().Model((*Message)(nil)).ModelTableExpr(aliasedTableExpression, store.table).Set("status = ?", status).Set("sent_at = ?", time.Now().UTC().Add(-time.Hour)).Where("1 = 1").Exec(t.Context()); nil != updateErr {
                    t.Fatalf("set the status %s: %v", status, updateErr)
                }
            }

            setStatus(StatusDead)
            requeued, requeueErr := store.RequeueDead(runtimeInstance, RequeueDeadOptions{Ids: ids, Limit: bound.Of(total)})
            requireBounded("requeue by id", requeued, requeueErr)

            setStatus(StatusDead)
            requeued, requeueErr = store.RequeueDead(runtimeInstance, RequeueDeadOptions{Limit: bound.Of(total)})
            requireBounded("requeue", requeued, requeueErr)

            setStatus(StatusSent)
            pruned, pruneErr := store.PruneSent(runtimeInstance, PruneSentOptions{SentBefore: time.Now(), Limit: bound.Of(total)})
            requireBounded("prune", pruned, pruneErr)
        })
    }
}

func TestStore_OnMysqlALargePruneWaitsForNoRowItDoesNotName(t *testing.T) {
    store := outboxMysqlTestStore(t)
    sentAt := time.Now().UTC().Add(-time.Hour)
    insertRows(t, store, 40000, StatusSent, sentAt)
    insertRows(t, store, 1, StatusPending, time.Time{})

    held, beginErr := store.database.BeginTx(t.Context(), nil)
    if nil != beginErr {
        t.Fatalf("begin: %v", beginErr)
    }
    defer held.Rollback()

    if _, lockErr := held.NewUpdate().Model((*Message)(nil)).ModelTableExpr(aliasedTableExpression, store.table).Set("attempts = 1").Where("id = (SELECT * FROM (SELECT MAX(id) FROM ?) AS last)", store.table).Exec(t.Context()); nil != lockErr {
        t.Fatalf("hold the pending row: %v", lockErr)
    }

    pruneContext, cancelPrune := context.WithTimeout(t.Context(), 20*time.Second)
    defer cancelPrune()

    if pruned, pruneErr := store.PruneSent(outboxTestRuntime(pruneContext), PruneSentOptions{SentBefore: time.Now(), Limit: bound.Of(40000)}); nil != pruneErr || 40000 != pruned {
        t.Fatalf("expected the prune past a row another transaction holds, got %d and %v", pruned, pruneErr)
    }
}

func TestStore_OnMysqlAClaimReadsItsTransportNameExactly(t *testing.T) {
    store := outboxMysqlTestStore(t)
    /* mysql 8's default collation, whatever the test database declares */
    if _, alterErr := store.database.ExecContext(t.Context(), "ALTER TABLE ? MODIFY transport VARCHAR(64) CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci", store.table); nil != alterErr {
        t.Fatalf("set the default collation: %v", alterErr)
    }

    runtimeInstance := outboxTestRuntime(t.Context())
    if enqueueErr := store.Enqueue(runtimeInstance, store.database, "payload", EnqueueOptions{Transport: "Orders"}); nil != enqueueErr {
        t.Fatalf("enqueue: %v", enqueueErr)
    }

    for transport, expected := range map[string]int{"orders": 0, "Orders": 1} {
        claimed, claimErr := store.ClaimDueMessages(runtimeInstance, ClaimOptions{Transport: transport})
        if nil != claimErr || expected != len(claimed) {
            t.Fatalf("expected %d rows for %s, got %d and %v", expected, transport, len(claimed), claimErr)
        }
    }
}

func TestStore_OnPgsqlAnInvalidClaimIndexIsRefused(t *testing.T) {
    store := outboxTestStore(t)
    runtimeInstance := outboxTestRuntime(t.Context())
    indexName := claimIndexName(store.TableName())

    setValid := func(valid bool) {
        t.Helper()

        if _, updateErr := store.database.ExecContext(t.Context(), "UPDATE pg_index SET indisvalid = ? WHERE indexrelid = ?::regclass", valid, indexName); nil != updateErr {
            t.Fatalf("set the index validity: %v", updateErr)
        }
    }

    setValid(false)
    if schemaErr := store.EnsureSchema(runtimeInstance); false == errors.Is(schemaErr, ErrClaimIndexStale) || false == strings.Contains(schemaErr.Error(), "is invalid") {
        t.Fatalf("expected the invalid index refused, got %v", schemaErr)
    }

    setValid(true)
    if schemaErr := store.EnsureSchema(runtimeInstance); nil != schemaErr {
        t.Fatalf("expected the finished index accepted, got %v", schemaErr)
    }
}
