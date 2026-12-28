package outbox

import (
    "context"
    "errors"
    "strings"
    "sync"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/uptrace/bun"
)

type statementIdsHook struct {
    mutex   sync.Mutex
    largest int
    planned []string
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
    if isLocking := false == strings.HasPrefix(event.Query, "SELECT") || true == strings.Contains(event.Query, "FOR UPDATE"); true == isLocking && false == strings.Contains(event.Query, "FORCE INDEX (PRIMARY)") {
        instance.planned = append(instance.planned, event.Query[:min(len(event.Query), 80)])
    }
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

func holdLastRow(t *testing.T, store *Store) bun.Tx {
    t.Helper()

    held, beginErr := store.database.BeginTx(t.Context(), nil)
    if nil != beginErr {
        t.Fatalf("begin: %v", beginErr)
    }

    if _, lockErr := held.NewUpdate().Model((*Message)(nil)).ModelTableExpr(aliasedTableExpression, store.table).Set("attempts = attempts + 1").Where("id = (SELECT * FROM (SELECT MAX(id) FROM ?) AS last)", store.table).Exec(t.Context()); nil != lockErr {
        t.Fatalf("hold the last row: %v", lockErr)
    }

    return held
}

/* the ids named are nearly the whole table, where mysql's planner prefers a scan over the primary key ranges */
func TestStore_OnMysqlNoStatementWaitsForARowItDoesNotName(t *testing.T) {
    store := outboxMysqlTestStore(t)
    hook := &statementIdsHook{}
    store.database.AddQueryHook(hook)
    insertRows(t, store, maximumStatementIds+1, StatusPending, time.Time{})

    ids := []int64{}
    claimToken := ""
    steps := []struct {
        name   string
        status string
        touch  func(runtimeInstance containercontract.Runtime) (int, error)
    }{
        {"claim", StatusPending, func(runtimeInstance containercontract.Runtime) (int, error) {
            claimed, claimErr := store.ClaimDueMessages(runtimeInstance, ClaimOptions{Limit: bound.Of(maximumStatementIds), Visibility: bound.Of(time.Hour)})
            for _, pending := range claimed {
                ids = append(ids, pending.Id)
                claimToken = pending.ClaimToken
            }

            return len(claimed), claimErr
        }},
        {"release", "", func(runtimeInstance containercontract.Runtime) (int, error) {
            return store.ReleaseClaims(runtimeInstance, ids, claimToken, ReleaseClaimsOptions{})
        }},
        {"requeue", StatusDead, func(runtimeInstance containercontract.Runtime) (int, error) {
            return store.RequeueDead(runtimeInstance, RequeueDeadOptions{Ids: ids, Limit: bound.Of(maximumStatementIds)})
        }},
        {"prune", StatusSent, func(runtimeInstance containercontract.Runtime) (int, error) {
            return store.PruneSent(runtimeInstance, PruneSentOptions{SentBefore: time.Now(), Limit: bound.Of(maximumStatementIds)})
        }},
    }

    for _, step := range steps {
        if "" != step.status {
            if _, updateErr := store.database.NewUpdate().Model((*Message)(nil)).ModelTableExpr(aliasedTableExpression, store.table).Set("status = ?", step.status).Set("sent_at = ?", time.Now().UTC().Add(-time.Hour)).Where("1 = 1").Exec(t.Context()); nil != updateErr {
                t.Fatalf("%s: set the status: %v", step.name, updateErr)
            }
        }
        if StatusSent == step.status {
            if _, updateErr := store.database.ExecContext(t.Context(), "UPDATE ? SET status = ? ORDER BY id DESC LIMIT 1", store.table, StatusPending); nil != updateErr {
                t.Fatalf("%s: keep the last row pending: %v", step.name, updateErr)
            }
        }
        if _, analyzeErr := store.database.ExecContext(t.Context(), "ANALYZE TABLE ?", store.table); nil != analyzeErr {
            t.Fatalf("%s: analyze: %v", step.name, analyzeErr)
        }

        held := holdLastRow(t, store)
        stepContext, cancelStep := context.WithTimeout(t.Context(), 20*time.Second)
        touched, stepErr := step.touch(outboxTestRuntime(stepContext))
        cancelStep()
        if rollbackErr := held.Rollback(); nil != rollbackErr {
            t.Fatalf("%s: free the last row: %v", step.name, rollbackErr)
        }

        if nil != stepErr || maximumStatementIds != touched {
            t.Errorf("%s: expected %d rows past the one another transaction holds, got %d and %v", step.name, maximumStatementIds, touched, stepErr)
        }
    }

    if 0 != len(hook.planned) {
        t.Errorf("expected the primary key forced in every statement that locks rows by id, got %q", hook.planned)
    }
}

/* the default table is named as the model's alias, which a delete that lists its table repeats */
func TestStore_OnMysqlTheDefaultTableIsPruned(t *testing.T) {
    /* a database of its own: the default table of the shared one may belong to an application */
    const databaseName = "melody_example_outbox_default_table_test"
    server := outboxMysqlTestDatabase(t, "")
    if _, createErr := server.ExecContext(t.Context(), "CREATE DATABASE IF NOT EXISTS ?", bun.Ident(databaseName)); nil != createErr {
        t.Skipf("the user of MYSQL_DSN may not create a database: %v", createErr)
    }
    t.Cleanup(func() {
        _, _ = server.ExecContext(context.Background(), "DROP DATABASE IF EXISTS ?", bun.Ident(databaseName))
    })

    store := outboxMysqlTestStoreOn(t, outboxMysqlTestDatabase(t, databaseName), DefaultTableName)
    insertRows(t, store, 3, StatusSent, time.Now().UTC().Add(-time.Hour))
    insertRows(t, store, 1, StatusPending, time.Time{})

    if pruned, pruneErr := store.PruneSent(outboxTestRuntime(t.Context()), PruneSentOptions{SentBefore: time.Now()}); nil != pruneErr || 3 != pruned {
        t.Fatalf("expected the three sent rows pruned, got %d and %v", pruned, pruneErr)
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
