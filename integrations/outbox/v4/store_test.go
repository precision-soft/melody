package outbox

import (
    "context"
    "database/sql"
    "errors"
    "fmt"
    "math"
    "reflect"
    "strings"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/messagebus"
    "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect/pgdialect"
    "github.com/uptrace/bun/driver/pgdriver"
)

/* a table of this suite's own, so the third major's suite, which owns DefaultTableName in the same database, can run beside it */
const outboxTestTableName = "melody_outbox_v4_test"

func TestStore_ClaimMarksInFlightAndHidesFromNextClaim(t *testing.T) {
    store := outboxTestStore(t)
    ctx := context.Background()

    enqueueOutboxRows(t, store, 3)

    claimed, claimErr := store.ClaimDueMessages(outboxTestRuntime(ctx), ClaimOptions{Limit: bound.Of(10), Visibility: bound.Of(time.Minute)})
    if nil != claimErr {
        t.Fatalf("claim: %v", claimErr)
    }
    if 3 != len(claimed) {
        t.Fatalf("expected to claim all three due rows, got %d", len(claimed))
    }

    again, againErr := store.ClaimDueMessages(outboxTestRuntime(ctx), ClaimOptions{Limit: bound.Of(10), Visibility: bound.Of(time.Minute)})
    if nil != againErr {
        t.Fatalf("second claim: %v", againErr)
    }
    if 0 != len(again) {
        t.Fatalf("expected claimed rows to be hidden from the next claim, got %d", len(again))
    }
}

func TestStore_ClaimSkipsRowLockedByAnotherTransaction(t *testing.T) {
    store := outboxTestStore(t)
    ctx := context.Background()

    const rowCount = 5
    enqueueOutboxRows(t, store, rowCount)

    var lowest Message
    if scanErr := store.database.NewSelect().Model(&lowest).ModelTableExpr(aliasedTableExpression, store.table).Order("id ASC").Limit(1).Scan(ctx); nil != scanErr {
        t.Fatalf("find lowest id: %v", scanErr)
    }

    holdTx, beginErr := store.database.BeginTx(ctx, nil)
    if nil != beginErr {
        t.Fatalf("begin holding tx: %v", beginErr)
    }
    defer holdTx.Rollback()

    var held Message
    if lockErr := holdTx.NewSelect().Model(&held).ModelTableExpr(aliasedTableExpression, store.table).Where("id = ?", lowest.Id).For("UPDATE").Scan(ctx); nil != lockErr {
        t.Fatalf("lock row: %v", lockErr)
    }

    claimCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
    defer cancel()

    claimed, claimErr := store.ClaimDueMessages(outboxTestRuntime(claimCtx), ClaimOptions{Limit: bound.Of(rowCount), Visibility: bound.Of(time.Minute)})
    if nil != claimErr {
        t.Fatalf("claim blocked or errored; a held row must be skipped, not waited on: %v", claimErr)
    }

    for _, pending := range claimed {
        if pending.Id == lowest.Id {
            t.Fatalf("claimed row %d while another transaction held its lock", lowest.Id)
        }
    }

    if rowCount-1 != len(claimed) {
        t.Fatalf("expected to claim every row but the locked one (%d), got %d", rowCount-1, len(claimed))
    }
}

func TestStore_AClaimWhoseCandidatesAnotherClaimHoldsReadsPastThem(t *testing.T) {
    store := outboxTestStore(t)
    ctx := context.Background()

    enqueueOutboxRows(t, store, 6)

    var ids []int64
    if scanErr := store.database.NewSelect().TableExpr("?", store.table).Column("id").Order("id ASC").Scan(ctx, &ids); nil != scanErr || 6 != len(ids) {
        t.Fatalf("read the ids: %v %v", ids, scanErr)
    }

    holdTx, beginErr := store.database.BeginTx(ctx, nil)
    if nil != beginErr {
        t.Fatalf("begin holding tx: %v", beginErr)
    }
    defer holdTx.Rollback()

    held := make([]Message, 0)
    if lockErr := holdTx.NewSelect().Model(&held).ModelTableExpr(aliasedTableExpression, store.table).Where("id IN (?)", bun.In(ids[:3])).For("UPDATE").Scan(ctx); nil != lockErr || 3 != len(held) {
        t.Fatalf("lock the first batch: %v", lockErr)
    }

    claimCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
    defer cancel()

    claimed, claimErr := store.ClaimDueMessages(outboxTestRuntime(claimCtx), ClaimOptions{Limit: bound.Of(3), Visibility: bound.Of(time.Minute)})
    if nil != claimErr {
        t.Fatalf("claim: %v", claimErr)
    }

    if 3 != len(claimed) || ids[3] != claimed[0].Id || ids[5] != claimed[2].Id {
        t.Fatalf("expected the three rows behind the held batch, %v, got %+v", ids[3:], claimed)
    }
}

func TestStore_StaleResolveDoesNotClobberResolvedRow(t *testing.T) {
    store := outboxTestStore(t)
    ctx := context.Background()

    enqueueOutboxRows(t, store, 1)

    claimed, claimErr := store.ClaimDueMessages(outboxTestRuntime(ctx), ClaimOptions{Limit: bound.Of(10), Visibility: bound.Of(time.Minute)})
    if nil != claimErr || 1 != len(claimed) {
        t.Fatalf("claim: %v (got %d)", claimErr, len(claimed))
    }
    id := claimed[0].Id

    if sentErr := store.MarkSent(outboxTestRuntime(ctx), id, claimed[0].ClaimToken, MarkSentOptions{}); nil != sentErr {
        t.Fatalf("mark sent: %v", sentErr)
    }

    staleWrites := map[string]error{
        "MarkSent":             store.MarkSent(outboxTestRuntime(ctx), id, "stale-claim-token", MarkSentOptions{}),
        "Reschedule":           store.Reschedule(outboxTestRuntime(ctx), id, "stale-claim-token", RescheduleOptions{Attempts: 1, AvailableAt: time.Now(), LastError: "stale"}),
        "Reschedule uncharged": store.Reschedule(outboxTestRuntime(ctx), id, "stale-claim-token", RescheduleOptions{AvailableAt: time.Now(), LastError: "stale", Uncharged: true}),
        "MarkDead":             store.MarkDead(outboxTestRuntime(ctx), id, "stale-claim-token", MarkDeadOptions{Attempts: 1, LastError: "stale"}),
    }
    for name, staleErr := range staleWrites {
        if false == errors.Is(staleErr, ErrClaimLost) {
            t.Fatalf("expected the stale %s to answer ErrClaimLost, got %v", name, staleErr)
        }
    }

    var row Message
    if scanErr := store.database.NewSelect().Model(&row).ModelTableExpr(aliasedTableExpression, store.table).Where("id = ?", id).Scan(ctx); nil != scanErr {
        t.Fatalf("reload row: %v", scanErr)
    }

    if StatusSent != row.Status {
        t.Fatalf("expected the row to stay sent despite the stale reschedule, got %q", row.Status)
    }
}

func TestStore_RecordDeliveryAttemptIncrementsPerRowNotClaim(t *testing.T) {
    store := outboxTestStore(t)
    ctx := context.Background()

    enqueueOutboxRows(t, store, 1)

    claimed, claimErr := store.ClaimDueMessages(outboxTestRuntime(ctx), ClaimOptions{Limit: bound.Of(10), Visibility: bound.Of(time.Minute)})
    if nil != claimErr || 1 != len(claimed) {
        t.Fatalf("claim: %v (got %d)", claimErr, len(claimed))
    }
    if 0 != claimed[0].DeliveryAttempts {
        t.Fatalf("expected the claim to leave delivery_attempts at 0, got %d", claimed[0].DeliveryAttempts)
    }
    id := claimed[0].Id

    first, recordErr := store.RecordDeliveryAttempt(outboxTestRuntime(ctx), id, claimed[0].ClaimToken, RecordDeliveryAttemptOptions{})
    if nil != recordErr {
        t.Fatalf("record delivery attempt: %v", recordErr)
    }
    if false == first.Claimed || 1 != first.DeliveryAttempts {
        t.Fatalf("expected the first recorded attempt to return 1 and claimed, got %d claimed=%v", first.DeliveryAttempts, first.Claimed)
    }

    second, secondErr := store.RecordDeliveryAttempt(outboxTestRuntime(ctx), id, claimed[0].ClaimToken, RecordDeliveryAttemptOptions{})
    if nil != secondErr {
        t.Fatalf("second record: %v", secondErr)
    }
    if false == second.Claimed || 2 != second.DeliveryAttempts {
        t.Fatalf("expected the second recorded attempt to return 2 and claimed, got %d claimed=%v", second.DeliveryAttempts, second.Claimed)
    }
}

func TestStore_RecordDeliveryAttemptReportsUnclaimedWhenNotInFlight(t *testing.T) {
    store := outboxTestStore(t)
    ctx := context.Background()

    enqueueOutboxRows(t, store, 1)

    claimed, claimErr := store.ClaimDueMessages(outboxTestRuntime(ctx), ClaimOptions{Limit: bound.Of(10), Visibility: bound.Of(time.Minute)})
    if nil != claimErr || 1 != len(claimed) {
        t.Fatalf("claim: %v (got %d)", claimErr, len(claimed))
    }
    id := claimed[0].Id

    if sentErr := store.MarkSent(outboxTestRuntime(ctx), id, claimed[0].ClaimToken, MarkSentOptions{}); nil != sentErr {
        t.Fatalf("mark sent: %v", sentErr)
    }

    unclaimed, recordErr := store.RecordDeliveryAttempt(outboxTestRuntime(ctx), id, claimed[0].ClaimToken, RecordDeliveryAttemptOptions{})
    if nil != recordErr {
        t.Fatalf("record delivery attempt: %v", recordErr)
    }
    if true == unclaimed.Claimed || 0 != unclaimed.DeliveryAttempts {
        t.Fatalf("expected a resolved (no longer in-flight) row to report claimed=false and no count, got %d claimed=%v", unclaimed.DeliveryAttempts, unclaimed.Claimed)
    }
}

func TestStore_StaleClaimTokenCannotClobberReclaimedRow(t *testing.T) {
    store := outboxTestStore(t)
    ctx := context.Background()

    enqueueOutboxRows(t, store, 1)

    firstClaim, firstErr := store.ClaimDueMessages(outboxTestRuntime(ctx), ClaimOptions{Limit: bound.Of(10), Visibility: bound.Of(1 * time.Millisecond)})
    if nil != firstErr || 1 != len(firstClaim) {
        t.Fatalf("first claim: %v (got %d)", firstErr, len(firstClaim))
    }

    time.Sleep(10 * time.Millisecond)

    secondClaim, secondErr := store.ClaimDueMessages(outboxTestRuntime(ctx), ClaimOptions{Limit: bound.Of(10), Visibility: bound.Of(time.Minute)})
    if nil != secondErr || 1 != len(secondClaim) {
        t.Fatalf("second claim: %v (got %d)", secondErr, len(secondClaim))
    }
    if firstClaim[0].ClaimToken == secondClaim[0].ClaimToken {
        t.Fatal("expected the re-claim to mint a distinct fencing token")
    }

    id := firstClaim[0].Id

    staleRecord, staleRecordErr := store.RecordDeliveryAttempt(outboxTestRuntime(ctx), id, firstClaim[0].ClaimToken, RecordDeliveryAttemptOptions{})
    if nil != staleRecordErr {
        t.Fatalf("stale record: %v", staleRecordErr)
    }
    if true == staleRecord.Claimed {
        t.Fatal("expected the stale claim's RecordDeliveryAttempt to report claimed=false after re-claim")
    }

    if sentErr := store.MarkSent(outboxTestRuntime(ctx), id, firstClaim[0].ClaimToken, MarkSentOptions{}); false == errors.Is(sentErr, ErrClaimLost) {
        t.Fatalf("expected the stale mark sent to answer ErrClaimLost, got %v", sentErr)
    }

    freshRecord, freshRecordErr := store.RecordDeliveryAttempt(outboxTestRuntime(ctx), id, secondClaim[0].ClaimToken, RecordDeliveryAttemptOptions{})
    if nil != freshRecordErr {
        t.Fatalf("fresh record: %v", freshRecordErr)
    }
    if false == freshRecord.Claimed {
        t.Fatal("expected the current owner's RecordDeliveryAttempt to report claimed=true after a stale resolution")
    }
}

func TestStore_InFlightRowResurfacesAfterVisibility(t *testing.T) {
    store := outboxTestStore(t)
    ctx := context.Background()

    enqueueOutboxRows(t, store, 1)

    first, firstErr := store.ClaimDueMessages(outboxTestRuntime(ctx), ClaimOptions{Limit: bound.Of(10), Visibility: bound.Of(50 * time.Millisecond)})
    if nil != firstErr {
        t.Fatalf("first claim: %v", firstErr)
    }
    if 1 != len(first) {
        t.Fatalf("expected to claim the row, got %d", len(first))
    }

    time.Sleep(120 * time.Millisecond)

    second, secondErr := store.ClaimDueMessages(outboxTestRuntime(ctx), ClaimOptions{Limit: bound.Of(10), Visibility: bound.Of(time.Minute)})
    if nil != secondErr {
        t.Fatalf("second claim: %v", secondErr)
    }
    if 1 != len(second) || first[0].Id != second[0].Id {
        t.Fatalf("expected the in-flight row to re-surface after its visibility lapsed, got %+v", second)
    }
}

func TestClaimLimit_RefusesANonPositiveLimitAndOneAboveTheMaximum(t *testing.T) {
    for _, refused := range []int{0, -1, math.MinInt, maximumBatchSize + 1, 1 << 40, math.MaxInt} {
        if _, limitErr := claimLimit(refused); nil == limitErr {
            t.Fatalf("expected %d refused", refused)
        }
    }

    for input, expected := range map[int]int{1: 1, 1024: 1024, maximumBatchSize: maximumBatchSize} {
        limit, limitErr := claimLimit(input)
        if nil != limitErr {
            t.Fatalf("expected %d accepted, got %v", input, limitErr)
        }
        if expected != limit {
            t.Fatalf("expected %d to become %d, got %d", input, expected, limit)
        }
    }
}

func TestStore_ClaimDueMessagesRefusesANonPositiveLimitBeforeAnyQuery(t *testing.T) {
    sqldb := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN("postgres://nobody:nothing@127.0.0.1:1/nowhere?sslmode=disable")))
    t.Cleanup(func() {
        sqldb.Close()
    })

    store := NewStore(bun.NewDB(sqldb, pgdialect.New()), &stringCodec{}, StoreConfig{})

    pending, claimErr := store.ClaimDueMessages(outboxTestRuntime(context.Background()), ClaimOptions{Limit: bound.Of(0), Visibility: bound.Of(time.Minute)})
    if nil == claimErr || nil != pending {
        t.Fatalf("expected the zero limit refused before any query, got %v, %v", pending, claimErr)
    }
    if "ClaimOptions.Limit" != exception.LogContext(claimErr, exception.LogContextOptions{})["field"] {
        t.Fatalf("expected the refusal to name ClaimOptions.Limit, got %v", exception.LogContext(claimErr, exception.LogContextOptions{}))
    }
}

type claimQueryHook struct {
    queries []string
}

func (instance *claimQueryHook) BeforeQuery(ctx context.Context, event *bun.QueryEvent) context.Context {
    return ctx
}

func (instance *claimQueryHook) AfterQuery(ctx context.Context, event *bun.QueryEvent) {
    instance.queries = append(instance.queries, event.Query)
}

func TestStore_AnOversizedClaimLimitIsRefusedBeforeAnyQuery(t *testing.T) {
    store := outboxTestStore(t)
    hook := &claimQueryHook{}
    store.database.AddQueryHook(hook)

    if _, claimErr := store.ClaimDueMessages(outboxTestRuntime(context.Background()), ClaimOptions{Limit: bound.Of(math.MaxInt32), Visibility: bound.Of(time.Minute)}); nil == claimErr {
        t.Fatalf("expected an oversized claim limit refused")
    }

    if 0 != len(hook.queries) {
        t.Fatalf("expected no query for a refused limit, got %v", hook.queries)
    }

    if _, claimErr := store.ClaimDueMessages(outboxTestRuntime(context.Background()), ClaimOptions{Limit: bound.Of(maximumBatchSize), Visibility: bound.Of(time.Minute)}); nil != claimErr {
        t.Fatalf("claim: %v", claimErr)
    }

    for _, query := range hook.queries {
        if true == strings.Contains(query, "LIMIT 100000") {
            return
        }
    }

    t.Fatalf("expected the claim at the maximum composed with LIMIT 100000, got %v", hook.queries)
}

func TestStore_AnUnchargedRescheduleHandsTheRowBackAsNeverTried(t *testing.T) {
    store := outboxTestStore(t)
    ctx := context.Background()

    enqueueOutboxRows(t, store, 1)

    claimed, claimErr := store.ClaimDueMessages(outboxTestRuntime(ctx), ClaimOptions{Limit: bound.Of(10), Visibility: bound.Of(time.Minute)})
    if nil != claimErr || 1 != len(claimed) {
        t.Fatalf("claim: %v (got %d)", claimErr, len(claimed))
    }

    if _, recordErr := store.RecordDeliveryAttempt(outboxTestRuntime(ctx), claimed[0].Id, claimed[0].ClaimToken, RecordDeliveryAttemptOptions{}); nil != recordErr {
        t.Fatalf("record delivery attempt: %v", recordErr)
    }

    if handBackErr := store.Reschedule(outboxTestRuntime(ctx), claimed[0].Id, claimed[0].ClaimToken, RescheduleOptions{AvailableAt: time.Now().Add(-time.Second), LastError: "broker unreachable", Uncharged: true}); nil != handBackErr {
        t.Fatalf("hand back: %v", handBackErr)
    }

    reclaimed, reclaimErr := store.ClaimDueMessages(outboxTestRuntime(ctx), ClaimOptions{Limit: bound.Of(10), Visibility: bound.Of(time.Minute)})
    if nil != reclaimErr || 1 != len(reclaimed) {
        t.Fatalf("expected the row pending and due again: %v (got %d)", reclaimErr, len(reclaimed))
    }

    if 0 != reclaimed[0].Attempts || 0 != reclaimed[0].DeliveryAttempts {
        t.Fatalf("expected neither counter charged, got attempts %d delivery attempts %d", reclaimed[0].Attempts, reclaimed[0].DeliveryAttempts)
    }

    if _, recordErr := store.RecordDeliveryAttempt(outboxTestRuntime(ctx), reclaimed[0].Id, reclaimed[0].ClaimToken, RecordDeliveryAttemptOptions{}); nil != recordErr {
        t.Fatalf("record the re-claim's delivery attempt: %v", recordErr)
    }

    if staleErr := store.Reschedule(outboxTestRuntime(ctx), reclaimed[0].Id, claimed[0].ClaimToken, RescheduleOptions{AvailableAt: time.Now(), LastError: "stale", Uncharged: true}); false == errors.Is(staleErr, ErrClaimLost) {
        t.Fatalf("expected a stale hand back to answer ErrClaimLost, got %v", staleErr)
    }

    again, _ := store.ClaimDueMessages(outboxTestRuntime(ctx), ClaimOptions{Limit: bound.Of(10), Visibility: bound.Of(time.Minute)})
    if 0 != len(again) {
        t.Fatalf("expected the stale claim token to leave the re-claimed row in flight, got %d due", len(again))
    }
}

func TestStore_AnUnchargedRescheduleHandsBackARowWhoseDeliveryCountIsZero(t *testing.T) {
    store := outboxTestStore(t)
    ctx := context.Background()

    enqueueOutboxRows(t, store, 1)

    claimed, claimErr := store.ClaimDueMessages(outboxTestRuntime(ctx), ClaimOptions{Limit: bound.Of(10), Visibility: bound.Of(time.Minute)})
    if nil != claimErr || 1 != len(claimed) {
        t.Fatalf("claim: %v (got %d)", claimErr, len(claimed))
    }

    if handBackErr := store.Reschedule(outboxTestRuntime(ctx), claimed[0].Id, claimed[0].ClaimToken, RescheduleOptions{AvailableAt: time.Now().Add(-time.Second), LastError: "broker unreachable", Uncharged: true}); nil != handBackErr {
        t.Fatalf("hand back: %v", handBackErr)
    }

    reclaimed, reclaimErr := store.ClaimDueMessages(outboxTestRuntime(ctx), ClaimOptions{Limit: bound.Of(10), Visibility: bound.Of(time.Minute)})
    if nil != reclaimErr || 1 != len(reclaimed) {
        t.Fatalf("expected the row pending and due again with its count left at zero: %v (got %d)", reclaimErr, len(reclaimed))
    }

    if 0 != reclaimed[0].DeliveryAttempts {
        t.Fatalf("expected the delivery count floored at zero, got %d", reclaimed[0].DeliveryAttempts)
    }
}

func TestStore_AnUnchargedRescheduleRefusesAnAttemptsCountBeforeAnyQuery(t *testing.T) {
    sqldb := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN("postgres://nobody:nothing@127.0.0.1:1/nowhere?sslmode=disable")))
    t.Cleanup(func() {
        sqldb.Close()
    })

    store := NewStore(bun.NewDB(sqldb, pgdialect.New()), &stringCodec{}, StoreConfig{})

    rescheduleErr := store.Reschedule(outboxTestRuntime(context.Background()), 1, "token", RescheduleOptions{Attempts: 3, AvailableAt: time.Now(), Uncharged: true})
    if nil == rescheduleErr || "RescheduleOptions.Attempts" != exception.LogContext(rescheduleErr, exception.LogContextOptions{})["field"] {
        t.Fatalf("expected the attempts refused naming RescheduleOptions.Attempts, got %v", rescheduleErr)
    }
}

func TestStore_AClaimWithItsBoundsLeftOutTakesTheDefaultLimitAndVisibility(t *testing.T) {
    store := outboxTestStore(t)
    ctx := context.Background()

    enqueueOutboxRows(t, store, DefaultClaimLimit+1)

    claimStartedAt := time.Now().UTC()
    claimed, claimErr := store.ClaimDueMessages(outboxTestRuntime(ctx), ClaimOptions{})
    if nil != claimErr || DefaultClaimLimit != len(claimed) {
        t.Fatalf("expected the default limit of %d rows, got %d, %v", DefaultClaimLimit, len(claimed), claimErr)
    }

    hiddenUntil := reloadOutboxRow(t, store, claimed[0].Id).AvailableAt
    if hiddenUntil.Before(claimStartedAt.Add(DefaultClaimVisibility-time.Minute)) || hiddenUntil.After(time.Now().UTC().Add(DefaultClaimVisibility+time.Minute)) {
        t.Fatalf("expected the row hidden for the default visibility of %s, hidden until %s", DefaultClaimVisibility, hiddenUntil)
    }

    for _, testCase := range []struct {
        field   string
        options ClaimOptions
    }{
        {field: "ClaimOptions.Limit", options: ClaimOptions{Limit: bound.UnlimitedCount()}},
        {field: "ClaimOptions.Limit", options: ClaimOptions{Limit: bound.Of(100001)}},
        {field: "ClaimOptions.Visibility", options: ClaimOptions{Visibility: bound.UnlimitedDuration()}},
        {field: "ClaimOptions.Visibility", options: ClaimOptions{Visibility: bound.Of(time.Duration(0))}},
    } {
        _, refusal := store.ClaimDueMessages(outboxTestRuntime(ctx), testCase.options)
        if nil == refusal || testCase.field != exception.LogContext(refusal, exception.LogContextOptions{})["field"] {
            t.Fatalf("expected a refusal naming %s, got %v", testCase.field, refusal)
        }
    }
}

func reloadOutboxRow(t *testing.T, store *Store, id int64) Message {
    t.Helper()

    var row Message
    if scanErr := store.database.NewSelect().Model(&row).ModelTableExpr(aliasedTableExpression, store.table).Where("id = ?", id).Scan(context.Background()); nil != scanErr {
        t.Fatalf("reload row %d: %v", id, scanErr)
    }

    return row
}

func TestStore_ReleaseClaimsHandsBackOnlyTheNamedRowsStillClaimedUnderTheToken(t *testing.T) {
    store := outboxTestStore(t)
    runtimeInstance := outboxTestRuntime(context.Background())

    enqueueOutboxRows(t, store, 3)

    claimed, claimErr := store.ClaimDueMessages(runtimeInstance, ClaimOptions{Limit: bound.Of(3), Visibility: bound.Of(time.Hour)})
    if nil != claimErr || 3 != len(claimed) {
        t.Fatalf("claim: %v (got %d)", claimErr, len(claimed))
    }

    token := claimed[0].ClaimToken
    if _, recordErr := store.RecordDeliveryAttempt(runtimeInstance, claimed[0].Id, token, RecordDeliveryAttemptOptions{}); nil != recordErr {
        t.Fatalf("record: %v", recordErr)
    }

    if sentErr := store.MarkSent(runtimeInstance, claimed[1].Id, token, MarkSentOptions{}); nil != sentErr {
        t.Fatalf("mark sent: %v", sentErr)
    }

    enqueueOutboxRows(t, store, 1)
    other, otherErr := store.ClaimDueMessages(runtimeInstance, ClaimOptions{Limit: bound.Of(1), Visibility: bound.Of(time.Hour)})
    if nil != otherErr || 1 != len(other) {
        t.Fatalf("second claim: %v (got %d)", otherErr, len(other))
    }

    released, releaseErr := store.ReleaseClaims(runtimeInstance, []int64{claimed[0].Id, claimed[1].Id, other[0].Id}, token, ReleaseClaimsOptions{})
    if nil != releaseErr || 1 != released {
        t.Fatalf("expected the one named row still claimed under the token released, got %d: %v", released, releaseErr)
    }

    row := reloadOutboxRow(t, store, claimed[0].Id)
    if StatusPending != row.Status || row.AvailableAt.After(time.Now()) || 0 != row.Attempts {
        t.Fatalf("expected row %d pending, available now, attempts unchanged, got %+v", claimed[0].Id, row)
    }

    if StatusInFlight != reloadOutboxRow(t, store, claimed[2].Id).Status {
        t.Fatal("expected the row the release does not name kept claimed")
    }

    if 1 != reloadOutboxRow(t, store, claimed[0].Id).DeliveryAttempts {
        t.Fatal("expected the recorded delivery attempt kept")
    }

    if StatusSent != reloadOutboxRow(t, store, claimed[1].Id).Status {
        t.Fatal("expected the sent row untouched")
    }

    if StatusInFlight != reloadOutboxRow(t, store, other[0].Id).Status {
        t.Fatal("expected the row claimed under another token untouched")
    }
}

func markOutboxRowsDead(t *testing.T, store *Store, count int) []int64 {
    t.Helper()

    runtimeInstance := outboxTestRuntime(context.Background())
    enqueueOutboxRows(t, store, count)

    claimed, claimErr := store.ClaimDueMessages(runtimeInstance, ClaimOptions{Limit: bound.Of(count), Visibility: bound.Of(time.Hour)})
    if nil != claimErr || count != len(claimed) {
        t.Fatalf("claim: %v (got %d)", claimErr, len(claimed))
    }

    ids := make([]int64, 0, count)
    for _, pending := range claimed {
        if _, recordErr := store.RecordDeliveryAttempt(runtimeInstance, pending.Id, pending.ClaimToken, RecordDeliveryAttemptOptions{}); nil != recordErr {
            t.Fatalf("record: %v", recordErr)
        }

        if deadErr := store.MarkDead(runtimeInstance, pending.Id, pending.ClaimToken, MarkDeadOptions{Attempts: 3, LastError: "poison"}); nil != deadErr {
            t.Fatalf("mark dead: %v", deadErr)
        }

        ids = append(ids, pending.Id)
    }

    return ids
}

func TestStore_RequeueDeadReturnsTheSelectedDeadRowsWithTheirCountersReset(t *testing.T) {
    store := outboxTestStore(t)
    runtimeInstance := outboxTestRuntime(context.Background())

    dead := markOutboxRowsDead(t, store, 3)
    enqueueOutboxRows(t, store, 1)

    requeued, requeueErr := store.RequeueDead(runtimeInstance, RequeueDeadOptions{Ids: []int64{dead[1]}})
    if nil != requeueErr || 1 != requeued {
        t.Fatalf("expected the one named dead row requeued, got %d: %v", requeued, requeueErr)
    }

    row := reloadOutboxRow(t, store, dead[1])
    if StatusPending != row.Status || 0 != row.Attempts || 0 != row.DeliveryAttempts || "poison" != row.LastError || row.AvailableAt.After(time.Now()) {
        t.Fatalf("expected the row pending, counters reset, last_error kept, got %+v", row)
    }

    if StatusDead != reloadOutboxRow(t, store, dead[0]).Status {
        t.Fatal("expected the row not named left dead")
    }

    every, everyErr := store.RequeueDead(runtimeInstance, RequeueDeadOptions{Limit: bound.Of(1)})
    if nil != everyErr || 2 != every {
        t.Fatalf("expected the pass to requeue both remaining dead rows in batches of one, got %d: %v", every, everyErr)
    }

    if rest, restErr := store.RequeueDead(runtimeInstance, RequeueDeadOptions{}); nil != restErr || 0 != rest {
        t.Fatalf("expected no dead row left, got %d: %v", rest, restErr)
    }

    if _, negativeErr := store.RequeueDead(runtimeInstance, RequeueDeadOptions{Limit: bound.Of(-1)}); nil == negativeErr {
        t.Fatal("expected a negative limit refused")
    }
}

func TestStore_PruneSentDeletesOnlyRowsSentBeforeTheCutOff(t *testing.T) {
    store := outboxTestStore(t)
    runtimeInstance := outboxTestRuntime(context.Background())

    if _, zeroErr := store.PruneSent(runtimeInstance, PruneSentOptions{}); nil == zeroErr {
        t.Fatal("expected a zero cut-off refused")
    } else {
        expectErrorNamingField(t, zeroErr, "PruneSentOptions.SentBefore")
    }

    enqueueOutboxRows(t, store, 3)
    claimed, claimErr := store.ClaimDueMessages(runtimeInstance, ClaimOptions{Limit: bound.Of(3), Visibility: bound.Of(time.Hour)})
    if nil != claimErr || 3 != len(claimed) {
        t.Fatalf("claim: %v (got %d)", claimErr, len(claimed))
    }

    for _, pending := range claimed[:2] {
        if sentErr := store.MarkSent(runtimeInstance, pending.Id, pending.ClaimToken, MarkSentOptions{}); nil != sentErr {
            t.Fatalf("mark sent: %v", sentErr)
        }
    }

    old := time.Now().Add(-48 * time.Hour)
    if _, updateErr := store.database.NewUpdate().Model((*Message)(nil)).ModelTableExpr(aliasedTableExpression, store.table).Set("sent_at = ?", old).Where("id = ?", claimed[0].Id).Exec(context.Background()); nil != updateErr {
        t.Fatalf("age the send: %v", updateErr)
    }

    if _, updateErr := store.database.NewUpdate().Model((*Message)(nil)).ModelTableExpr(aliasedTableExpression, store.table).Set("created_at = ?", old).Where("id IN (?)", bun.In([]int64{claimed[1].Id, claimed[2].Id})).Exec(context.Background()); nil != updateErr {
        t.Fatalf("age rows: %v", updateErr)
    }

    dead := markOutboxRowsDead(t, store, 1)
    if _, updateErr := store.database.NewUpdate().Model((*Message)(nil)).ModelTableExpr(aliasedTableExpression, store.table).Set("created_at = ?", old).Where("id = ?", dead[0]).Exec(context.Background()); nil != updateErr {
        t.Fatalf("age dead row: %v", updateErr)
    }

    pruned, pruneErr := store.PruneSent(runtimeInstance, PruneSentOptions{SentBefore: time.Now().Add(-24 * time.Hour)})
    if nil != pruneErr || 1 != pruned {
        t.Fatalf("expected the one old sent row pruned, got %d: %v", pruned, pruneErr)
    }

    remaining := 0
    countErr := store.database.NewSelect().Model((*Message)(nil)).ModelTableExpr(aliasedTableExpression, store.table).ColumnExpr("count(*)").Where("id IN (?)", bun.In([]int64{claimed[0].Id, claimed[1].Id, claimed[2].Id, dead[0]})).Scan(context.Background(), &remaining)
    if nil != countErr || 3 != remaining {
        t.Fatalf("expected the row enqueued long ago and sent now, the old in-flight row and the old dead row kept, got %d: %v", remaining, countErr)
    }

    prunedRows := 0
    if prunedErr := store.database.NewSelect().Model((*Message)(nil)).ModelTableExpr(aliasedTableExpression, store.table).ColumnExpr("count(*)").Where("id = ?", claimed[0].Id).Scan(context.Background(), &prunedRows); nil != prunedErr || 0 != prunedRows {
        t.Fatalf("expected the row sent long ago to be the one pruned, got %d: %v", prunedRows, prunedErr)
    }

    enqueueOutboxRows(t, store, 2)
    more, moreErr := store.ClaimDueMessages(runtimeInstance, ClaimOptions{Limit: bound.Of(2), Visibility: bound.Of(time.Hour)})
    if nil != moreErr || 2 != len(more) {
        t.Fatalf("claim: %v (got %d)", moreErr, len(more))
    }

    for _, pending := range more {
        if sentErr := store.MarkSent(runtimeInstance, pending.Id, pending.ClaimToken, MarkSentOptions{}); nil != sentErr {
            t.Fatalf("mark sent: %v", sentErr)
        }
    }

    every, everyErr := store.PruneSent(runtimeInstance, PruneSentOptions{SentBefore: time.Now().Add(time.Hour), Limit: bound.Of(1)})
    if nil != everyErr || 3 != every {
        t.Fatalf("expected the pass to prune the three sent rows in batches of one, an older in-flight row passed over, got %d: %v", every, everyErr)
    }
}

func TestStore_RequeueDeadPassRequeuesEveryDeadRowOnceAcrossBatches(t *testing.T) {
    store := outboxTestStore(t)
    runtimeInstance := outboxTestRuntime(context.Background())

    dead := markOutboxRowsDead(t, store, 5)

    batches := 0
    store.maintenanceBatchDone = func() {
        batches++
    }

    requeued, requeueErr := store.RequeueDead(runtimeInstance, RequeueDeadOptions{Limit: bound.Of(2)})
    if nil != requeueErr || 5 != requeued || 3 != batches {
        t.Fatalf("expected five rows requeued in three batches of two, got %d in %d: %v", requeued, batches, requeueErr)
    }

    for _, id := range dead {
        if StatusPending != reloadOutboxRow(t, store, id).Status {
            t.Fatalf("expected row %d pending", id)
        }
    }
}

func TestStore_RequeueDeadPassVisitsARowThatDiesAgainBehindItsCursorOnlyOnce(t *testing.T) {
    store := outboxTestStore(t)
    runtimeInstance := outboxTestRuntime(context.Background())

    dead := markOutboxRowsDead(t, store, 4)

    store.maintenanceBatchDone = func() {
        store.maintenanceBatchDone = nil
        if _, updateErr := store.database.NewUpdate().Model((*Message)(nil)).ModelTableExpr(aliasedTableExpression, store.table).Set("status = ?", StatusDead).Where("id IN (?)", bun.In([]int64{dead[0], dead[1]})).Exec(context.Background()); nil != updateErr {
            t.Fatalf("kill the rows again: %v", updateErr)
        }
    }

    requeued, requeueErr := store.RequeueDead(runtimeInstance, RequeueDeadOptions{Limit: bound.Of(2)})
    if nil != requeueErr || 4 != requeued {
        t.Fatalf("expected the four rows requeued once each, got %d: %v", requeued, requeueErr)
    }

    for _, id := range dead[:2] {
        if StatusDead != reloadOutboxRow(t, store, id).Status {
            t.Fatalf("expected row %d, dead again behind the cursor or at it, left dead", id)
        }
    }
}

func TestStore_RequeueDeadPassLeavesARowThatDiesAfterItsStartAboveTheCeiling(t *testing.T) {
    store := outboxTestStore(t)
    runtimeInstance := outboxTestRuntime(context.Background())

    markOutboxRowsDead(t, store, 3)

    var later int64
    store.maintenanceBatchDone = func() {
        store.maintenanceBatchDone = nil
        enqueueOutboxRows(t, store, 1)
        if scanErr := store.database.NewSelect().Model((*Message)(nil)).ModelTableExpr(aliasedTableExpression, store.table).ColumnExpr("MAX(id)").Scan(context.Background(), &later); nil != scanErr {
            t.Fatalf("read the new row: %v", scanErr)
        }

        if _, updateErr := store.database.NewUpdate().Model((*Message)(nil)).ModelTableExpr(aliasedTableExpression, store.table).Set("status = ?", StatusDead).Where("id = ?", later).Exec(context.Background()); nil != updateErr {
            t.Fatalf("kill the new row: %v", updateErr)
        }
    }

    requeued, requeueErr := store.RequeueDead(runtimeInstance, RequeueDeadOptions{Limit: bound.Of(2)})
    if nil != requeueErr || 3 != requeued {
        t.Fatalf("expected the three rows dead at the start requeued, got %d: %v", requeued, requeueErr)
    }

    if 0 == later || StatusDead != reloadOutboxRow(t, store, later).Status {
        t.Fatal("expected the row dead after the start, above the ceiling, left dead")
    }
}

func TestStore_RequeueDeadPassRequeuesARowThatDiesAheadOfItsCursorBelowTheCeiling(t *testing.T) {
    store := outboxTestStore(t)
    runtimeInstance := outboxTestRuntime(context.Background())

    enqueueOutboxRows(t, store, 5)

    ids := make([]int64, 0)
    if scanErr := store.database.NewSelect().Model((*Message)(nil)).ModelTableExpr(aliasedTableExpression, store.table).Column("id").Order("id ASC").Scan(context.Background(), &ids); nil != scanErr || 5 != len(ids) {
        t.Fatalf("read the rows: %v", scanErr)
    }

    if _, updateErr := store.database.NewUpdate().Model((*Message)(nil)).ModelTableExpr(aliasedTableExpression, store.table).Set("status = ?", StatusDead).Where("id IN (?)", bun.In([]int64{ids[0], ids[1], ids[2], ids[4]})).Exec(context.Background()); nil != updateErr {
        t.Fatalf("kill the rows: %v", updateErr)
    }

    store.maintenanceBatchDone = func() {
        store.maintenanceBatchDone = nil
        if _, updateErr := store.database.NewUpdate().Model((*Message)(nil)).ModelTableExpr(aliasedTableExpression, store.table).Set("status = ?", StatusDead).Where("id = ?", ids[3]).Exec(context.Background()); nil != updateErr {
            t.Fatalf("kill the row ahead of the cursor: %v", updateErr)
        }
    }

    requeued, requeueErr := store.RequeueDead(runtimeInstance, RequeueDeadOptions{Limit: bound.Of(2)})
    if nil != requeueErr || 5 != requeued || StatusPending != reloadOutboxRow(t, store, ids[3]).Status {
        t.Fatalf("expected the row that died ahead of the cursor requeued with the four, got %d: %v", requeued, requeueErr)
    }
}

func TestStore_RequeueDeadPassFinishesTheBatchInFlightWhenInterrupted(t *testing.T) {
    store := outboxTestStore(t)
    runContext, cancel := context.WithCancel(context.Background())
    defer cancel()

    dead := markOutboxRowsDead(t, store, 4)
    store.maintenanceBatchSelected = cancel

    requeued, requeueErr := store.RequeueDead(outboxTestRuntime(runContext), RequeueDeadOptions{Limit: bound.Of(2)})
    if 2 != requeued || false == exception.ChainIs(requeueErr, context.Canceled) {
        t.Fatalf("expected the batch in flight finished and counted, then the cancellation answered, got %d: %v", requeued, requeueErr)
    }

    if StatusPending != reloadOutboxRow(t, store, dead[1]).Status || StatusDead != reloadOutboxRow(t, store, dead[2]).Status {
        t.Fatal("expected the first batch requeued and the second left dead")
    }
}

func TestStore_RequeueDeadPassEndsAtTheContextWithItsCount(t *testing.T) {
    store := outboxTestStore(t)
    runContext, cancel := context.WithCancel(context.Background())
    defer cancel()

    markOutboxRowsDead(t, store, 4)
    store.maintenanceBatchDone = cancel

    requeued, requeueErr := store.RequeueDead(outboxTestRuntime(runContext), RequeueDeadOptions{Limit: bound.Of(2)})
    if 2 != requeued || false == exception.ChainIs(requeueErr, context.Canceled) {
        t.Fatalf("expected the first batch counted and the cancellation answered, got %d: %v", requeued, requeueErr)
    }
}

func TestStore_RequeueDeadPassWhoseLastBatchAbsorbedTheCancellationIsComplete(t *testing.T) {
    for _, scenario := range []struct {
        name      string
        rows      int
        limit     int
        lastBatch int
    }{
        {name: "a short batch", rows: 3, limit: 10, lastBatch: 1},
        {name: "a full batch reaching the ceiling", rows: 4, limit: 2, lastBatch: 2},
    } {
        store := outboxTestStore(t)
        runContext, cancel := context.WithCancel(context.Background())

        markOutboxRowsDead(t, store, scenario.rows)

        batches := 0
        store.maintenanceBatchSelected = func() {
            batches++
            if scenario.lastBatch == batches {
                cancel()
            }
        }

        requeued, requeueErr := store.RequeueDead(outboxTestRuntime(runContext), RequeueDeadOptions{Limit: bound.Of(scenario.limit)})
        cancel()
        if nil != requeueErr || scenario.rows != requeued {
            t.Fatalf("%s: expected every row requeued and the pass complete, got %d: %v", scenario.name, requeued, requeueErr)
        }
    }
}

func TestStore_RequeueDeadPassEndsCompleteAfterAShortBatchBelowTheCeiling(t *testing.T) {
    store := outboxTestStore(t)
    runContext, cancel := context.WithCancel(context.Background())
    defer cancel()

    dead := markOutboxRowsDead(t, store, 4)

    store.maintenanceBatchDone = func() {
        store.maintenanceBatchDone = nil
        if _, updateErr := store.database.NewUpdate().Model((*Message)(nil)).ModelTableExpr(aliasedTableExpression, store.table).Set("status = ?", StatusPending).Where("id = ?", dead[3]).Exec(context.Background()); nil != updateErr {
            t.Fatalf("requeue the highest row elsewhere: %v", updateErr)
        }

        store.maintenanceBatchSelected = cancel
    }

    requeued, requeueErr := store.RequeueDead(outboxTestRuntime(runContext), RequeueDeadOptions{Limit: bound.Of(2)})
    if nil != requeueErr || 3 != requeued {
        t.Fatalf("expected the short batch to end the pass complete, got %d: %v", requeued, requeueErr)
    }
}

func TestStore_AMaintenanceBatchWaitingOnARowLockEndsAtItsTimeoutAfterACancel(t *testing.T) {
    store := outboxTestStoreWith(t, StoreConfig{MaintenanceBatchTimeout: bound.Of(500 * time.Millisecond)})
    ctx := context.Background()

    dead := markOutboxRowsDead(t, store, 3)

    holdTx, beginErr := store.database.BeginTx(ctx, nil)
    if nil != beginErr {
        t.Fatalf("begin holding tx: %v", beginErr)
    }

    held := make([]Message, 0)
    if lockErr := holdTx.NewSelect().Model(&held).ModelTableExpr(aliasedTableExpression, store.table).Where("id IN (?)", bun.In(dead)).For("UPDATE").Scan(ctx); nil != lockErr || 3 != len(held) {
        t.Fatalf("lock the rows: %v", lockErr)
    }

    releaseTimer := time.AfterFunc(4*time.Second, func() { _ = holdTx.Rollback() })
    defer func() {
        releaseTimer.Stop()
        _ = holdTx.Rollback()
    }()

    runContext, cancel := context.WithCancel(ctx)
    defer cancel()
    time.AfterFunc(200*time.Millisecond, cancel)

    started := time.Now()
    requeued, requeueErr := store.RequeueDead(outboxTestRuntime(runContext), RequeueDeadOptions{})
    elapsed := time.Since(started)

    if 2*time.Second < elapsed {
        t.Fatalf("expected the batch ended by its timeout, it ran %s", elapsed)
    }

    if 0 != requeued || storeMaintenanceBatchTimeoutRule.Name != exception.LogContext(requeueErr, exception.LogContextOptions{})["bound"] {
        t.Fatalf("expected the batch refused naming its bound, got %d: %v", requeued, requeueErr)
    }
}

func TestStore_TheMaintenancePassCeilingEndsAtTheBatchTimeout(t *testing.T) {
    store := outboxTestStoreWith(t, StoreConfig{MaintenanceBatchTimeout: bound.Of(500 * time.Millisecond)})
    ctx := context.Background()

    markOutboxRowsDead(t, store, 1)

    holdTx, beginErr := store.database.BeginTx(ctx, nil)
    if nil != beginErr {
        t.Fatalf("begin holding tx: %v", beginErr)
    }

    if _, lockErr := holdTx.ExecContext(ctx, "LOCK TABLE \""+store.TableName()+"\" IN ACCESS EXCLUSIVE MODE"); nil != lockErr {
        t.Fatalf("lock the table: %v", lockErr)
    }

    releaseTimer := time.AfterFunc(4*time.Second, func() { _ = holdTx.Rollback() })
    defer func() {
        releaseTimer.Stop()
        _ = holdTx.Rollback()
    }()

    started := time.Now()
    requeued, requeueErr := store.RequeueDead(outboxTestRuntime(ctx), RequeueDeadOptions{})
    elapsed := time.Since(started)

    if 2*time.Second < elapsed {
        t.Fatalf("expected the ceiling select ended by the batch timeout, it ran %s", elapsed)
    }

    if 0 != requeued || storeMaintenanceBatchTimeoutRule.Name != exception.LogContext(requeueErr, exception.LogContextOptions{})["bound"] {
        t.Fatalf("expected the pass refused naming its bound, got %d: %v", requeued, requeueErr)
    }
}

func TestNewStore_TheMaintenanceBatchTimeoutHasAnUnlimitedDoorAndAMinimum(t *testing.T) {
    database, _ := recordingDatabase(t, "pg")

    if store := NewStore(database, &stringCodec{}, StoreConfig{}); 30*time.Second != store.maintenanceBatchTimeout.Value || true == store.maintenanceBatchTimeout.Unlimited {
        t.Fatalf("expected the 30s default, got %+v", store.maintenanceBatchTimeout)
    }

    if store := NewStore(database, &stringCodec{}, StoreConfig{MaintenanceBatchTimeout: bound.UnlimitedDuration()}); false == store.maintenanceBatchTimeout.Unlimited {
        t.Fatal("expected unlimited admitted")
    }

    expectPanicNamingField(t, storeMaintenanceBatchTimeoutRule.Name, func() {
        NewStore(database, &stringCodec{}, StoreConfig{MaintenanceBatchTimeout: bound.Of(time.Duration(0))})
    })
}

func TestStore_EveryRepositoryDoorRefusesANilRuntime(t *testing.T) {
    store := &Store{}

    _, claimErr := store.ClaimDueMessages(nil, ClaimOptions{Limit: bound.Of(1), Visibility: bound.Of(time.Minute)})
    _, recordErr := store.RecordDeliveryAttempt(nil, 1, "token", RecordDeliveryAttemptOptions{})
    _, releaseErr := store.ReleaseClaims(nil, []int64{1}, "token", ReleaseClaimsOptions{})
    _, requeueErr := store.RequeueDead(nil, RequeueDeadOptions{})
    _, pruneErr := store.PruneSent(nil, PruneSentOptions{SentBefore: time.Now()})

    for name, doorErr := range map[string]error{
        "ClaimDueMessages":      claimErr,
        "RecordDeliveryAttempt": recordErr,
        "MarkSent":              store.MarkSent(nil, 1, "token", MarkSentOptions{}),
        "Reschedule":            store.Reschedule(nil, 1, "token", RescheduleOptions{Attempts: 1, AvailableAt: time.Now(), LastError: ""}),
        "Reschedule uncharged":  store.Reschedule(nil, 1, "token", RescheduleOptions{AvailableAt: time.Now(), LastError: "", Uncharged: true}),
        "MarkDead":              store.MarkDead(nil, 1, "token", MarkDeadOptions{Attempts: 1, LastError: ""}),
        "ReleaseClaims":         releaseErr,
        "RequeueDead":           requeueErr,
        "PruneSent":             pruneErr,
    } {
        if nil == doorErr || false == strings.Contains(doorErr.Error(), "the runtime is nil or carries no context") {
            t.Fatalf("%s: expected a nil runtime refused, got %v", name, doorErr)
        }
    }
}

func TestStore_ReleaseClaimsRefusesAnEmptyTokenAndTooManyRowsAndReleasesNothingForNoRow(t *testing.T) {
    store := &Store{}
    runtimeInstance := outboxTestRuntime(context.Background())

    if _, releaseErr := store.ReleaseClaims(runtimeInstance, []int64{1}, "", ReleaseClaimsOptions{}); nil == releaseErr || false == strings.Contains(releaseErr.Error(), "outbox claim release token is empty") {
        t.Fatalf("expected an empty claim token refused, got %v", releaseErr)
    }

    if _, releaseErr := store.ReleaseClaims(runtimeInstance, make([]int64, maximumBatchSize+1), "token", ReleaseClaimsOptions{}); nil == releaseErr || false == strings.Contains(releaseErr.Error(), "more rows than the maximum batch size") {
        t.Fatalf("expected more ids than the maximum batch size refused, got %v", releaseErr)
    }

    if released, releaseErr := store.ReleaseClaims(runtimeInstance, nil, "token", ReleaseClaimsOptions{}); nil != releaseErr || 0 != released {
        t.Fatalf("expected no row named to release nothing, got %d: %v", released, releaseErr)
    }
}

func TestStore_RequeueDeadRefusesMoreIdsThanItsLimit(t *testing.T) {
    store := &Store{}

    _, requeueErr := store.RequeueDead(outboxTestRuntime(context.Background()), RequeueDeadOptions{Ids: []int64{1, 2, 3}, Limit: bound.Of(2)})
    if nil == requeueErr || false == strings.Contains(requeueErr.Error(), "outbox requeue names more rows than its limit") {
        t.Fatalf("expected more ids than the limit refused, got %v", requeueErr)
    }

    logContext := exception.LogContext(requeueErr, exception.LogContextOptions{})
    if "RequeueDeadOptions.Ids" != logContext["field"] {
        t.Fatalf("expected the refusal to name RequeueDeadOptions.Ids, got %v", logContext)
    }
}

func TestStore_MarkSentRecordsTheSendTimeAndARowWithNoSendTimeIsNeverPruned(t *testing.T) {
    store := outboxTestStore(t)
    runtimeInstance := outboxTestRuntime(context.Background())

    enqueueOutboxRows(t, store, 2)
    claimed, claimErr := store.ClaimDueMessages(runtimeInstance, ClaimOptions{Limit: bound.Of(2), Visibility: bound.Of(time.Hour)})
    if nil != claimErr || 2 != len(claimed) {
        t.Fatalf("claim: %v (got %d)", claimErr, len(claimed))
    }

    before := time.Now().Add(-time.Second)
    for _, pending := range claimed {
        if sentErr := store.MarkSent(runtimeInstance, pending.Id, pending.ClaimToken, MarkSentOptions{}); nil != sentErr {
            t.Fatalf("mark sent: %v", sentErr)
        }
    }

    row := new(Message)
    if selectErr := store.database.NewSelect().Model(row).ModelTableExpr(aliasedTableExpression, store.table).Where("id = ?", claimed[0].Id).Scan(context.Background()); nil != selectErr {
        t.Fatalf("select: %v", selectErr)
    }

    if true == row.SentAt.IsZero() || true == row.SentAt.Before(before) || true == row.SentAt.After(time.Now().Add(time.Second)) {
        t.Fatalf("expected the send time recorded now, got %v", row.SentAt)
    }

    if _, updateErr := store.database.NewUpdate().Model((*Message)(nil)).ModelTableExpr(aliasedTableExpression, store.table).Set("sent_at = NULL").Where("id = ?", claimed[1].Id).Exec(context.Background()); nil != updateErr {
        t.Fatalf("clear the send time: %v", updateErr)
    }

    pruned, pruneErr := store.PruneSent(runtimeInstance, PruneSentOptions{SentBefore: time.Now().Add(time.Hour)})
    if nil != pruneErr || 1 != pruned {
        t.Fatalf("expected only the row with a send time pruned, got %d: %v", pruned, pruneErr)
    }
}

func outboxTableRowCount(t *testing.T, store *Store, tableName string) int {
    t.Helper()

    count := 0
    if scanErr := store.database.NewRaw("SELECT count(*) FROM ?", bun.Ident(tableName)).Scan(context.Background(), &count); nil != scanErr {
        t.Fatalf("count %s: %v", tableName, scanErr)
    }

    return count
}

func TestStore_TheTableNameIsTheConfigs(t *testing.T) {
    defaultStore := outboxTestStore(t)
    enqueueOutboxRows(t, defaultStore, 1)

    if _, dropErr := defaultStore.database.NewRaw("DROP TABLE IF EXISTS orders_outbox").Exec(context.Background()); nil != dropErr {
        t.Fatalf("drop: %v", dropErr)
    }

    store := outboxTestStoreWith(t, StoreConfig{TableName: "orders_outbox"})
    t.Cleanup(func() { _, _ = store.database.NewRaw("DROP TABLE IF EXISTS orders_outbox").Exec(context.Background()) })
    if "orders_outbox" != store.TableName() {
        t.Fatalf("expected the configured table name, got %q", store.TableName())
    }

    runtimeInstance := outboxTestRuntime(context.Background())
    enqueueOutboxRows(t, store, 5)

    claimed, claimErr := store.ClaimDueMessages(runtimeInstance, ClaimOptions{Limit: bound.Of(5), Visibility: bound.Of(time.Hour)})
    if nil != claimErr || 5 != len(claimed) {
        t.Fatalf("claim: %v (got %d)", claimErr, len(claimed))
    }

    for _, pending := range claimed {
        if "orders_outbox" != pending.Table {
            t.Fatalf("expected the claimed row to name its table, got %q", pending.Table)
        }

        if recordResult, recordErr := store.RecordDeliveryAttempt(runtimeInstance, pending.Id, pending.ClaimToken, RecordDeliveryAttemptOptions{}); nil != recordErr || false == recordResult.Claimed {
            t.Fatalf("record: %v (recorded %v)", recordErr, recordResult.Claimed)
        }
    }

    for _, step := range []error{
        store.MarkSent(runtimeInstance, claimed[0].Id, claimed[0].ClaimToken, MarkSentOptions{}),
        store.Reschedule(runtimeInstance, claimed[1].Id, claimed[1].ClaimToken, RescheduleOptions{Attempts: 1, AvailableAt: time.Now().Add(time.Hour), LastError: "retry"}),
        store.Reschedule(runtimeInstance, claimed[2].Id, claimed[2].ClaimToken, RescheduleOptions{AvailableAt: time.Now().Add(time.Hour), LastError: "outage", Uncharged: true}),
        store.MarkDead(runtimeInstance, claimed[3].Id, claimed[3].ClaimToken, MarkDeadOptions{Attempts: 3, LastError: "poison"}),
    } {
        if nil != step {
            t.Fatalf("resolution: %v", step)
        }
    }

    if released, releaseErr := store.ReleaseClaims(runtimeInstance, []int64{claimed[4].Id}, claimed[4].ClaimToken, ReleaseClaimsOptions{}); nil != releaseErr || 1 != released {
        t.Fatalf("release: %v (released %d)", releaseErr, released)
    }

    if requeued, requeueErr := store.RequeueDead(runtimeInstance, RequeueDeadOptions{}); nil != requeueErr || 1 != requeued {
        t.Fatalf("requeue dead: %v (requeued %d)", requeueErr, requeued)
    }

    if pruned, pruneErr := store.PruneSent(runtimeInstance, PruneSentOptions{SentBefore: time.Now().Add(time.Hour)}); nil != pruneErr || 1 != pruned {
        t.Fatalf("prune: %v (pruned %d)", pruneErr, pruned)
    }

    if 4 != outboxTableRowCount(t, store, "orders_outbox") {
        t.Fatalf("expected four rows left in orders_outbox, got %d", outboxTableRowCount(t, store, "orders_outbox"))
    }

    if 1 != outboxTableRowCount(t, store, outboxTestTableName) {
        t.Fatalf("expected %s untouched, got %d rows", outboxTestTableName, outboxTableRowCount(t, store, outboxTestTableName))
    }
}

func TestStore_AMalformedTableNameIsRefused(t *testing.T) {
    database := bun.NewDB(sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN("postgres://nobody@127.0.0.1:1/none?sslmode=disable"))), pgdialect.New())
    defer database.Close()

    if DefaultTableName != NewStore(database, &stringCodec{}, StoreConfig{}).TableName() {
        t.Fatalf("expected an empty table name to take the default")
    }

    if strings.Repeat("a", 63) != NewStore(database, &stringCodec{}, StoreConfig{TableName: strings.Repeat("a", 63)}).TableName() {
        t.Fatalf("expected a 63-character identifier admitted on postgresql")
    }

    for _, tableName := range []string{"a.b", "a b", "a`", "1orders", "orders-outbox", strings.Repeat("a", 64), strings.Repeat("a", 65)} {
        expectPanicNamingField(t, "StoreConfig.TableName", func() {
            NewStore(database, &stringCodec{}, StoreConfig{TableName: tableName})
        })
    }

    expectPanicNamingField(t, "StoreConfig.Headers.MaxCount", func() {
        NewStore(database, &stringCodec{}, StoreConfig{Headers: messagebus.HeaderLimitsConfig{MaxCount: bound.UnlimitedCount()}})
    })
}

func TestStore_EnqueueStoresHeadersAndTransportAndTheClaimReturnsThem(t *testing.T) {
    store := outboxTestStore(t)
    ctx := context.Background()
    runtimeInstance := outboxTestRuntime(ctx)

    if enqueueErr := store.Enqueue(outboxTestRuntime(ctx), store.database, "plain", EnqueueOptions{}); nil != enqueueErr {
        t.Fatalf("enqueue: %v", enqueueErr)
    }

    if enqueueErr := store.Enqueue(outboxTestRuntime(ctx), store.database, "named", EnqueueOptions{Headers: map[string]string{"request-id": "request-7"}, Transport: "orders"}); nil != enqueueErr {
        t.Fatalf("enqueue: %v", enqueueErr)
    }

    nullColumns := 0
    if scanErr := store.database.NewRaw("SELECT count(*) FROM melody_outbox_v4_test WHERE headers IS NULL AND transport IS NULL").Scan(ctx, &nullColumns); nil != scanErr || 1 != nullColumns {
        t.Fatalf("expected NULL for both columns left out, got %d: %v", nullColumns, scanErr)
    }

    plain, plainErr := store.ClaimDueMessages(runtimeInstance, ClaimOptions{Limit: bound.Of(10), Visibility: bound.Of(time.Hour)})
    if nil != plainErr || 1 != len(plain) || "" != plain[0].Headers || "" != plain[0].Transport {
        t.Fatalf("expected the plain row with neither, got %+v: %v", plain, plainErr)
    }

    named, namedErr := store.ClaimDueMessages(runtimeInstance, ClaimOptions{Transport: "orders", Limit: bound.Of(10), Visibility: bound.Of(time.Hour)})
    if nil != namedErr || 1 != len(named) || `{"request-id":"request-7"}` != named[0].Headers || "orders" != named[0].Transport {
        t.Fatalf("expected the named row with its headers and transport, got %+v: %v", named, namedErr)
    }
}

func TestStore_AClaimSeesOnlyItsTransport(t *testing.T) {
    store := outboxTestStore(t)
    ctx := context.Background()
    runtimeInstance := outboxTestRuntime(ctx)

    for _, transportName := range []string{"", "a", "b", "", "a", "b"} {
        if enqueueErr := store.Enqueue(outboxTestRuntime(ctx), store.database, transportName, EnqueueOptions{Transport: transportName}); nil != enqueueErr {
            t.Fatalf("enqueue: %v", enqueueErr)
        }
    }

    seen := map[int64]bool{}
    for _, transportName := range []string{"", "a", "b"} {
        claimed, claimErr := store.ClaimDueMessages(runtimeInstance, ClaimOptions{Transport: transportName, Limit: bound.Of(10), Visibility: bound.Of(time.Hour)})
        if nil != claimErr || 2 != len(claimed) {
            t.Fatalf("claim %q: %v (got %d)", transportName, claimErr, len(claimed))
        }

        for _, pending := range claimed {
            if transportName != pending.Transport || true == seen[pending.Id] {
                t.Fatalf("claim %q answered a row of %q or a row twice", transportName, pending.Transport)
            }

            seen[pending.Id] = true
        }
    }
}

func TestStore_EnqueueAndClaimRefuseAMalformedTransportOrHeaders(t *testing.T) {
    store := outboxTestStoreWith(t, StoreConfig{Headers: messagebus.HeaderLimitsConfig{MaxCount: bound.Of(1)}})
    ctx := context.Background()

    expectErrorNamingField(t, store.Enqueue(outboxTestRuntime(ctx), store.database, "x", EnqueueOptions{Transport: "-orders"}), "EnqueueOptions.Transport")

    headersErr := store.Enqueue(outboxTestRuntime(ctx), store.database, "x", EnqueueOptions{Headers: map[string]string{"a": "1", "b": "2"}})
    if false == errors.Is(headersErr, messagebus.ErrHeadersRefused) {
        t.Fatalf("expected the enqueue refused by ErrHeadersRefused, got %v", headersErr)
    }
    expectErrorNamingField(t, headersErr, "StoreConfig.Headers.MaxCount")

    _, claimErr := store.ClaimDueMessages(outboxTestRuntime(ctx), ClaimOptions{Transport: "a b", Limit: bound.Of(1), Visibility: bound.Of(time.Hour)})
    expectErrorNamingField(t, claimErr, "ClaimOptions.Transport")

    if 0 != outboxTableRowCount(t, store, outboxTestTableName) {
        t.Fatalf("expected no row written by a refused enqueue")
    }
}

func TestStore_EnsureSchemaLeavesAnExistingTableAsItIs(t *testing.T) {
    store := outboxTestStore(t)
    ctx := context.Background()

    if _, dropErr := store.database.NewRaw("ALTER TABLE melody_outbox_v4_test DROP COLUMN headers").Exec(ctx); nil != dropErr {
        t.Fatalf("drop the column: %v", dropErr)
    }

    if schemaErr := store.EnsureSchema(outboxTestRuntime(ctx)); nil != schemaErr {
        t.Fatalf("ensure schema: %v", schemaErr)
    }

    columns := 0
    if scanErr := store.database.NewRaw("SELECT count(*) FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = 'melody_outbox_v4_test' AND column_name = 'headers'").Scan(ctx, &columns); nil != scanErr || 0 != columns {
        t.Fatalf("expected the existing table left without the column, got %d: %v", columns, scanErr)
    }

    if nilErr := store.EnsureSchema(nil); nil == nilErr || false == strings.Contains(nilErr.Error(), "the runtime is nil or carries no context") {
        t.Fatalf("expected a nil runtime refused, got %v", nilErr)
    }
}

func TestNewStore_RefusesADialectOtherThanMysqlAndPostgresqlNamingIt(t *testing.T) {
    sqldb := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN("postgres://nobody:nothing@127.0.0.1:1/nowhere?sslmode=disable")))
    t.Cleanup(func() {
        sqldb.Close()
    })

    defer func() {
        recoveredErr, isError := recover().(error)
        if false == isError {
            t.Fatal("expected a refusal of the sqlite dialect")
        }

        logContext := exception.LogContext(recoveredErr, exception.LogContextOptions{})
        if "database" != logContext["argument"] || "sqlite" != logContext["dialect"] {
            t.Fatalf("expected the refusal to name the argument and the dialect, got %v", logContext)
        }
    }()

    NewStore(bun.NewDB(sqldb, foreignDialect{Dialect: pgdialect.New()}), &stringCodec{}, StoreConfig{})
}

func TestStore_EnsureSchema_ExecutesExactlyTheSchemaStatements(t *testing.T) {
    for _, dialectName := range []string{"mysql", "pgsql"} {
        database, connector := recordingDatabase(t, dialectName)
        store := NewStore(database, &stringCodec{}, StoreConfig{})

        if schemaErr := store.EnsureSchema(outboxTestRuntime(context.Background())); nil != schemaErr {
            t.Fatalf("%s: ensure schema: %v", dialectName, schemaErr)
        }

        statements, _ := store.SchemaStatements()
        if "pgsql" == dialectName {
            statements = append([]string{fmt.Sprintf("SELECT pg_advisory_xact_lock(%d)", schemaAdvisoryLockKey("melody_outbox"))}, statements...)
        }

        if executed := connector.executed(); false == reflect.DeepEqual(statements, executed) {
            t.Fatalf("%s: expected exactly the schema statements executed\n%v\ngot\n%v", dialectName, statements, executed)
        }
    }
}

func TestStore_EnsureSchema_OnMysqlCreatesTheClaimIndexATableLacks(t *testing.T) {
    database, connector := recordingDatabase(t, "mysql")
    connector.claimIndexMissing = true
    store := NewStore(database, &stringCodec{}, StoreConfig{})

    if schemaErr := store.EnsureSchema(outboxTestRuntime(context.Background())); nil != schemaErr {
        t.Fatalf("ensure schema: %v", schemaErr)
    }

    statements, _ := store.SchemaStatements()
    expected := append(statements, "CREATE INDEX `melody_outbox_claim` ON `melody_outbox` (`transport`, `status`, `id`, `available_at`)")
    if executed := connector.executed(); false == reflect.DeepEqual(expected, executed) {
        t.Fatalf("expected the statements and the index\n%v\ngot\n%v", expected, executed)
    }
}

func TestStore_EnsureSchema_AcceptsAClaimIndexAConcurrentCreationWonOnBothDialects(t *testing.T) {
    for _, dialectName := range []string{"mysql", "pgsql"} {
        database, connector := recordingDatabase(t, dialectName)
        connector.claimIndexMissing = true
        connector.createIndexFails = true
        connector.concurrentCreation = true
        store := NewStore(database, &stringCodec{}, StoreConfig{})

        if schemaErr := store.EnsureSchema(outboxTestRuntime(context.Background())); nil != schemaErr {
            t.Fatalf("%s: expected the index another instance created read back and accepted, got %v", dialectName, schemaErr)
        }
    }
}

func TestStore_EnsureSchema_RefusesAFailedClaimIndexNoneCreatedOnBothDialects(t *testing.T) {
    for _, dialectName := range []string{"mysql", "pgsql"} {
        database, connector := recordingDatabase(t, dialectName)
        connector.claimIndexMissing = true
        connector.createIndexFails = true
        store := NewStore(database, &stringCodec{}, StoreConfig{})

        if schemaErr := store.EnsureSchema(outboxTestRuntime(context.Background())); nil == schemaErr {
            t.Fatalf("%s: expected a failed index creation with no index in place refused", dialectName)
        }
    }
}

func TestStore_EnsureSchema_RefusesAClaimIndexOnTheEarlierColumnsOnBothDialects(t *testing.T) {
    for _, dialectName := range []string{"mysql", "pgsql"} {
        database, connector := recordingDatabase(t, dialectName)
        connector.claimIndexStale = true
        store := NewStore(database, &stringCodec{}, StoreConfig{})

        schemaErr := store.EnsureSchema(outboxTestRuntime(context.Background()))
        if false == errors.Is(schemaErr, ErrClaimIndexStale) || "transport, status, available_at" != exception.FromError(schemaErr).Context()["columns"] {
            t.Fatalf("%s: expected the claim index on the earlier columns refused naming them, got %v", dialectName, schemaErr)
        }
    }
}

func TestMaintenanceBatchSize_DefaultsAbsentAndZeroAndRefusesOutOfBounds(t *testing.T) {
    for name, limit := range map[string]bound.Count{"absent": {}, "zero": bound.Of(0)} {
        if batchSize, batchSizeErr := maintenanceBatchSize(limit); nil != batchSizeErr || DefaultMaintenanceBatchSize != batchSize {
            t.Fatalf("expected %s to read as the default batch, got %d: %v", name, batchSize, batchSizeErr)
        }
    }

    if batchSize, batchSizeErr := maintenanceBatchSize(bound.Of(7)); nil != batchSizeErr || 7 != batchSize {
        t.Fatalf("expected a set limit kept, got %d: %v", batchSize, batchSizeErr)
    }

    if limit, limitErr := maintenanceLimit(bound.Count{}); nil != limitErr || maximumBatchSize != limit {
        t.Fatalf("expected an absent requeue limit to read as the maximum batch, got %d: %v", limit, limitErr)
    }

    for name, limit := range map[string]bound.Count{"negative": bound.Of(-1), "above the maximum": bound.Of(maximumBatchSize + 1), "unlimited": bound.UnlimitedCount()} {
        if _, batchSizeErr := maintenanceBatchSize(limit); nil == batchSizeErr {
            t.Fatalf("expected a %s limit refused", name)
        }
    }
}

type outboxPassedDeadlineContext struct {
    context.Context
    deadline time.Time
}

func (instance outboxPassedDeadlineContext) Deadline() (time.Time, bool) {
    return instance.deadline, true
}

func TestStore_AMaintenanceBatchFailingAtItsDeadlineBeforeTheContextIsDoneNamesItsBound(t *testing.T) {
    store := &Store{maintenanceBatchTimeout: bound.Resolved[time.Duration]{Value: 500 * time.Millisecond}}
    cause := errors.New("i/o timeout")

    passed := outboxPassedDeadlineContext{Context: context.Background(), deadline: time.Now().Add(-time.Millisecond)}
    failure := store.maintenanceBatchFailure(passed, cause)
    if storeMaintenanceBatchTimeoutRule.Name != exception.LogContext(failure, exception.LogContextOptions{})["bound"] {
        t.Fatalf("expected a failure at a passed deadline to name its bound, got %v", failure)
    }

    ahead := outboxPassedDeadlineContext{Context: context.Background(), deadline: time.Now().Add(time.Hour)}
    if failure := store.maintenanceBatchFailure(ahead, cause); cause != failure {
        t.Fatalf("expected a failure before the deadline handed on as it is, got %v", failure)
    }

    if failure := store.maintenanceBatchFailure(context.Background(), cause); cause != failure {
        t.Fatalf("expected a failure with no deadline handed on as it is, got %v", failure)
    }
}

func TestStore_TheClaimSelectsOneStatusAtATimeAndAnswersBothInIdOrderUnderTheLimit(t *testing.T) {
    store := outboxTestStore(t)
    ctx := context.Background()

    enqueueOutboxRows(t, store, 4)

    lapsed, lapsedErr := store.ClaimDueMessages(outboxTestRuntime(ctx), ClaimOptions{Limit: bound.Of(2), Visibility: bound.Of(time.Millisecond)})
    if nil != lapsedErr || 2 != len(lapsed) {
        t.Fatalf("first claim: %d rows, %v", len(lapsed), lapsedErr)
    }

    time.Sleep(20 * time.Millisecond)

    hook := &claimQueryHook{}
    store.database.AddQueryHook(hook)

    claimed, claimErr := store.ClaimDueMessages(outboxTestRuntime(ctx), ClaimOptions{Limit: bound.Of(3), Visibility: bound.Of(time.Minute)})
    if nil != claimErr || 3 != len(claimed) {
        t.Fatalf("second claim: %d rows, %v", len(claimed), claimErr)
    }

    if lapsed[0].Id != claimed[0].Id || lapsed[1].Id != claimed[1].Id || claimed[1].Id >= claimed[2].Id {
        t.Fatalf("expected the lapsed rows first and the claim in id order, got %d %d %d", claimed[0].Id, claimed[1].Id, claimed[2].Id)
    }

    for _, query := range hook.queries {
        if true == strings.Contains(query, "SELECT") && true == strings.Contains(query, "status IN") {
            t.Fatalf("expected one status per select, an IN walking the primary key, got %s", query)
        }
    }
}

/* changeBetweenClaimPhasesHook runs change once, right after the unlocked candidate read of the in-flight rows, outside the claim's transaction */
type changeBetweenClaimPhasesHook struct {
    change func()
    done   bool
}

func (instance *changeBetweenClaimPhasesHook) BeforeQuery(ctx context.Context, event *bun.QueryEvent) context.Context {
    return ctx
}

func (instance *changeBetweenClaimPhasesHook) AfterQuery(ctx context.Context, event *bun.QueryEvent) {
    if true == instance.done || false == strings.Contains(event.Query, "SELECT") || false == strings.Contains(event.Query, "'"+StatusInFlight+"'") || true == strings.Contains(event.Query, "FOR UPDATE") {
        return
    }

    instance.done = true
    instance.change()
}

func TestStore_TheClaimJudgesEachCandidateAgainAsItsLockReadsIt(t *testing.T) {
    store := outboxTestStore(t)
    ctx := context.Background()

    enqueueOutboxRows(t, store, 3)

    var ids []int64
    if scanErr := store.database.NewSelect().TableExpr("?", store.table).Column("id").Order("id ASC").Scan(ctx, &ids); nil != scanErr || 3 != len(ids) {
        t.Fatalf("read the ids: %v %v", ids, scanErr)
    }

    hook := &changeBetweenClaimPhasesHook{change: func() {
        if _, sentErr := store.database.NewUpdate().TableExpr("?", store.table).Set("status = ?", StatusSent).Where("id = ?", ids[0]).Exec(ctx); nil != sentErr {
            t.Errorf("mark sent: %v", sentErr)
        }

        if _, laterErr := store.database.NewUpdate().TableExpr("?", store.table).Set("available_at = ?", time.Now().Add(time.Hour)).Where("id = ?", ids[1]).Exec(ctx); nil != laterErr {
            t.Errorf("push back: %v", laterErr)
        }
    }}
    store.database.AddQueryHook(hook)

    claimed, claimErr := store.ClaimDueMessages(outboxTestRuntime(ctx), ClaimOptions{Limit: bound.Of(10), Visibility: bound.Of(time.Minute)})
    if nil != claimErr || false == hook.done {
        t.Fatalf("claim: %v (hook ran %t)", claimErr, hook.done)
    }

    if 1 != len(claimed) || ids[2] != claimed[0].Id {
        t.Fatalf("expected only the row still due as the lock reads it, %d, got %+v", ids[2], claimed)
    }
}
