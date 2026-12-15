package config

import (
    "context"
    "database/sql"
    "os"
    "testing"
    "time"

    outbox "github.com/precision-soft/melody/integrations/outbox/v4"
    _ "github.com/go-sql-driver/mysql"
    "github.com/precision-soft/melody/v4/.example/message"
    "github.com/precision-soft/melody/v4/bound"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    bun "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect/mysqldialect"
)

func outboxSchemaTestRuntime(ctx context.Context) melodycontainercontract.Runtime {
    return melodyruntime.NewRun(ctx, melodycontainer.NewContainer(melodycontainer.ContainerConfig{}).NewScope())
}

func outboxSchemaTestDatabase(t *testing.T) *bun.DB {
    t.Helper()

    dsn := os.Getenv("MYSQL_DSN")
    if "" == dsn {
        t.Skip("MYSQL_DSN not set; skipping the outbox schema MySQL twin")
    }

    sqlDatabase, openErr := sql.Open("mysql", dsn+"?parseTime=true")
    if nil != openErr {
        t.Fatalf("open: %v", openErr)
    }
    t.Cleanup(func() { _ = sqlDatabase.Close() })

    database := bun.NewDB(sqlDatabase, mysqldialect.New())
    t.Cleanup(func() { _, _ = database.NewRaw("DROP TABLE IF EXISTS orders_outbox").Exec(context.Background()) })

    return database
}

/* on a table of its own, since EnsureSchema adds no column to an existing table and the example's melody_outbox is the stack's */
func TestOutboxSchema_ACreatedTableHoldsEveryColumnAndAnExistingOneIsNotAlteredOnMySql(t *testing.T) {
    database := outboxSchemaTestDatabase(t)
    ctx := context.Background()

    if _, dropErr := database.NewRaw("DROP TABLE IF EXISTS schema_outbox").Exec(ctx); nil != dropErr {
        t.Fatalf("drop the table: %v", dropErr)
    }
    t.Cleanup(func() { _, _ = database.NewRaw("DROP TABLE IF EXISTS schema_outbox").Exec(context.Background()) })

    store := outbox.NewStore(database, &outboxNoticeCodec{}, outbox.StoreConfig{TableName: "schema_outbox"})
    if schemaErr := store.EnsureSchema(outboxSchemaTestRuntime(ctx)); nil != schemaErr {
        t.Fatalf("ensure schema: %v", schemaErr)
    }

    sentAtType := ""
    if scanErr := database.NewRaw("SELECT column_type FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = 'schema_outbox' AND column_name = 'sent_at'").Scan(ctx, &sentAtType); nil != scanErr || "datetime(6)" != sentAtType {
        t.Fatalf("expected sent_at as datetime(6), got %q: %v", sentAtType, scanErr)
    }

    nullable := 0
    if scanErr := database.NewRaw("SELECT count(*) FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = 'schema_outbox' AND column_name IN ('headers', 'transport') AND is_nullable = 'YES'").Scan(ctx, &nullable); nil != scanErr || 2 != nullable {
        t.Fatalf("expected the two nullable columns, got %d: %v", nullable, scanErr)
    }

    if _, dropErr := database.NewRaw("ALTER TABLE schema_outbox DROP COLUMN headers").Exec(ctx); nil != dropErr {
        t.Fatalf("drop the column: %v", dropErr)
    }

    if schemaErr := store.EnsureSchema(outboxSchemaTestRuntime(ctx)); nil != schemaErr {
        t.Fatalf("ensure schema again: %v", schemaErr)
    }

    headers := 0
    if scanErr := database.NewRaw("SELECT count(*) FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = 'schema_outbox' AND column_name = 'headers'").Scan(ctx, &headers); nil != scanErr || 0 != headers {
        t.Fatalf("expected the existing table left as it was, got %d: %v", headers, scanErr)
    }
}

func TestOutboxSchema_AConfiguredTableServesTheClaimTheResolutionsAndTheRequeueOnMySql(t *testing.T) {
    database := outboxSchemaTestDatabase(t)
    ctx := context.Background()
    runtimeInstance := outboxSchemaTestRuntime(ctx)

    if _, dropErr := database.NewRaw("DROP TABLE IF EXISTS orders_outbox").Exec(ctx); nil != dropErr {
        t.Fatalf("drop: %v", dropErr)
    }

    store := outbox.NewStore(database, &outboxNoticeCodec{}, outbox.StoreConfig{TableName: "orders_outbox"})
    if schemaErr := store.EnsureSchema(runtimeInstance); nil != schemaErr {
        t.Fatalf("ensure schema: %v", schemaErr)
    }

    for _, reference := range []string{"sent", "dead"} {
        if enqueueErr := store.Enqueue(runtimeInstance, database, message.OutboxNotice{Reference: reference}, outbox.EnqueueOptions{Headers: map[string]string{"request-id": reference}, Transport: "notices"}); nil != enqueueErr {
            t.Fatalf("enqueue: %v", enqueueErr)
        }
    }

    /* a DATETIME column rounds the enqueue's fractional second, up as often as not, so the rows are due a second later */
    time.Sleep(1100 * time.Millisecond)

    claimed, claimErr := store.ClaimDueMessages(runtimeInstance, outbox.ClaimOptions{Transport: "notices", Limit: bound.Of(10), Visibility: bound.Of(time.Hour)})
    if nil != claimErr || 2 != len(claimed) || `{"request-id":"sent"}` != claimed[0].Headers {
        t.Fatalf("claim: %v (got %+v)", claimErr, claimed)
    }

    if markErr := store.MarkSent(runtimeInstance, claimed[0].Id, claimed[0].ClaimToken, outbox.MarkSentOptions{}); nil != markErr {
        t.Fatalf("mark sent: %v", markErr)
    }

    if deadErr := store.MarkDead(runtimeInstance, claimed[1].Id, claimed[1].ClaimToken, outbox.MarkDeadOptions{Attempts: 1, LastError: "poison"}); nil != deadErr {
        t.Fatalf("mark dead: %v", deadErr)
    }

    if requeued, requeueErr := store.RequeueDead(runtimeInstance, outbox.RequeueDeadOptions{}); nil != requeueErr || 1 != requeued {
        t.Fatalf("requeue dead: %v (requeued %d)", requeueErr, requeued)
    }

    if pruned, pruneErr := store.PruneSent(runtimeInstance, outbox.PruneSentOptions{SentBefore: time.Now().Add(time.Hour)}); nil != pruneErr || 1 != pruned {
        t.Fatalf("prune: %v (pruned %d)", pruneErr, pruned)
    }
}

func TestOutboxSchema_ACreatedTableHoldsALongBlobPayloadAndAnExistingOneIsLeftOnMySql(t *testing.T) {
    database := outboxSchemaTestDatabase(t)
    ctx := context.Background()
    runtimeInstance := outboxSchemaTestRuntime(ctx)
    t.Cleanup(func() { _, _ = database.NewRaw("DROP TABLE IF EXISTS payload_outbox").Exec(context.Background()) })

    payloadType := func() string {
        columnType := ""
        if scanErr := database.NewRaw("SELECT data_type FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = 'payload_outbox' AND column_name = 'payload'").Scan(ctx, &columnType); nil != scanErr {
            t.Fatalf("read the payload type: %v", scanErr)
        }

        return columnType
    }

    if _, dropErr := database.NewRaw("DROP TABLE IF EXISTS payload_outbox").Exec(ctx); nil != dropErr {
        t.Fatalf("drop: %v", dropErr)
    }

    store := outbox.NewStore(database, &outboxNoticeCodec{}, outbox.StoreConfig{TableName: "payload_outbox"})
    if schemaErr := store.EnsureSchema(runtimeInstance); nil != schemaErr {
        t.Fatalf("ensure schema: %v", schemaErr)
    }

    if "longblob" != payloadType() {
        t.Fatalf("expected a created table's payload a longblob, got %q", payloadType())
    }

    if _, alterErr := database.NewRaw("ALTER TABLE payload_outbox MODIFY COLUMN payload BLOB NOT NULL").Exec(ctx); nil != alterErr {
        t.Fatalf("narrow the payload: %v", alterErr)
    }

    if schemaErr := store.EnsureSchema(runtimeInstance); nil != schemaErr {
        t.Fatalf("ensure schema again: %v", schemaErr)
    }

    if "blob" != payloadType() {
        t.Fatalf("expected an existing table's payload left as it was, got %q", payloadType())
    }
}
