package outbox

import (
    "context"
    "crypto/rand"
    "database/sql"
    "encoding/base64"
    "encoding/json"
    "errors"
    "fmt"
    "regexp"
    "slices"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    melodymessagebus "github.com/precision-soft/melody/v4/messagebus"
    bun "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect"
)

/* Message is the outbox row; claim_token fences every transition write to its claim, since a re-claim returns the row to the same in-flight state. */
type Message struct {
    bun.BaseModel `bun:"table:melody_outbox"`

    Id               int64     `bun:"id,pk,autoincrement"`
    TypeName         string    `bun:"type_name,notnull"`
    Payload          []byte    `bun:"payload,notnull"`
    Status           string    `bun:"status,notnull"`
    Attempts         int       `bun:"attempts,notnull"`
    DeliveryAttempts int       `bun:"delivery_attempts,notnull"`
    AvailableAt      time.Time `bun:"available_at,notnull"`
    CreatedAt        time.Time `bun:"created_at,notnull"`
    SentAt           time.Time `bun:"sent_at,nullzero"`
    LastError        string    `bun:"last_error,nullzero"`
    ClaimToken       string    `bun:"claim_token,nullzero"`
    Headers          string    `bun:"headers,type:text,nullzero"`
    Transport        string    `bun:"transport,type:varchar(64),nullzero"`
}

/* StoreConfig configures a store beside its database and its codec; the zero value is the framework's. */
type StoreConfig struct {
    /* TableName is the store's table: DefaultTableName when left out, a plain identifier of at most 64 characters, 63 on postgresql. */
    TableName string

    Headers melodymessagebus.HeaderLimitsConfig

    /* MaintenanceBatchTimeout bounds one batch of a RequeueDead or PruneSent pass, 30s by default; see the README. */
    MaintenanceBatchTimeout bound.Duration
}

var storeMaintenanceBatchTimeoutRule = bound.Rule[time.Duration]{
    Name:              "StoreConfig.MaintenanceBatchTimeout",
    Default:           30 * time.Second,
    Minimum:           bound.TimeoutMinimum,
    UnlimitedAdmitted: true,
}

var tableNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)

/* select, update and delete keep the model's alias, which bun qualifies every column with; insert and create admit no alias */
const (
    aliasedTableExpression = "? AS ?TableAlias"
    bareTableExpression    = "?"
)

func NewStore(database *bun.DB, codec MessageCodec, config StoreConfig) *Store {
    if nil == database {
        exception.Panic(exception.NewError("outbox store database is nil", exceptioncontract.Context{"argument": "database"}, nil))
    }

    if nil == codec {
        exception.Panic(exception.NewError("outbox store codec is nil", exceptioncontract.Context{"argument": "codec"}, nil))
    }

    if dialectName := database.Dialect().Name(); dialect.MySQL != dialectName && dialect.PG != dialectName {
        exception.Panic(exception.NewError("outbox store supports mysql and postgresql only", exceptioncontract.Context{"argument": "database", "dialect": dialectName.String()}, nil))
    }

    tableName := config.TableName
    if "" == tableName {
        tableName = DefaultTableName
    }

    if false == tableNamePattern.MatchString(tableName) {
        exception.Panic(exception.NewError("outbox store table name must be a plain identifier", exceptioncontract.Context{"field": "StoreConfig.TableName", "value": tableName}, nil))
    }

    /* postgresql cuts an identifier past 63 bytes, so the claim index lookup by the written name would find nothing */
    if dialect.PG == database.Dialect().Name() && maximumIndexNameLength < len(tableName) {
        exception.Panic(exception.NewError("outbox store table name must be at most 63 characters on postgresql", exceptioncontract.Context{"field": "StoreConfig.TableName", "value": tableName}, nil))
    }

    headerLimits, headerLimitsErr := melodymessagebus.ResolveHeaderLimits(config.Headers, "StoreConfig.Headers")
    if nil != headerLimitsErr {
        exception.Panic(exception.FromError(headerLimitsErr))
    }

    maintenanceBatchTimeout, maintenanceBatchTimeoutErr := bound.Resolve(config.MaintenanceBatchTimeout, storeMaintenanceBatchTimeoutRule)
    if nil != maintenanceBatchTimeoutErr {
        exception.Panic(exception.FromError(maintenanceBatchTimeoutErr))
    }

    return &Store{
        database:                database,
        codec:                   codec,
        tableName:               tableName,
        table:                   bun.Ident(tableName),
        headerLimits:            headerLimits,
        maintenanceBatchTimeout: maintenanceBatchTimeout,
    }
}

type Store struct {
    database                *bun.DB
    codec                   MessageCodec
    tableName               string
    table                   bun.Ident
    headerLimits            melodymessagebus.HeaderLimits
    maintenanceBatchTimeout bound.Resolved[time.Duration]

    /* test hooks run after each maintenance batch and between its select and its statement; nil in production */
    maintenanceBatchDone     func()
    maintenanceBatchSelected func()
}

func (instance *Store) TableName() string {
    return instance.tableName
}

/* EnsureSchema executes SchemaStatements for demos and tests, adding the claim index to an existing table; production runs them from a migration. */
func (instance *Store) EnsureSchema(runtimeInstance containercontract.Runtime) error {
    if refuseErr := containercontract.RefuseNilRuntime(runtimeInstance, "outbox.Store.EnsureSchema"); nil != refuseErr {
        return refuseErr
    }

    if schemaErr := instance.ensureSchema(runtimeInstance); nil != schemaErr {
        return instance.withSchemaDefect(runtimeInstance.Context(), schemaErr)
    }

    return nil
}

func (instance *Store) ensureSchema(runtimeInstance containercontract.Runtime) error {
    statements, statementsErr := instance.SchemaStatements()
    if nil != statementsErr {
        return statementsErr
    }

    ctx := runtimeInstance.Context()
    indexName := claimIndexName(instance.tableName)

    if dialect.PG == instance.database.Dialect().Name() {
        if schemaErr := instance.ensurePgsqlSchema(ctx, statements, indexName); nil != schemaErr {
            return schemaErr
        }
    } else {
        for _, statement := range statements {
            if _, execErr := instance.database.ExecContext(ctx, statement); nil != execErr {
                return execErr
            }
        }
    }

    if dialect.MySQL == instance.database.Dialect().Name() {
        if indexErr := instance.ensureMysqlClaimIndex(ctx, indexName); nil != indexErr {
            return indexErr
        }
    }

    return instance.refuseStaleClaimIndex(ctx, indexName)
}

/* MySQL has no CREATE INDEX IF NOT EXISTS; a concurrent creation that wins is read back and accepted */
func (instance *Store) ensureMysqlClaimIndex(ctx context.Context, indexName string) error {
    columns, columnsErr := instance.claimIndexColumns(ctx, indexName)
    if nil != columnsErr || "" != columns {
        return columnsErr
    }

    _, createErr := instance.database.ExecContext(ctx, fmt.Sprintf("CREATE INDEX `%s` ON `%s` (`transport`, `status`, `id`, `available_at`)", indexName, instance.tableName))
    if nil == createErr {
        return nil
    }

    if columns, _ = instance.claimIndexColumns(ctx, indexName); "" != columns {
        return nil
    }

    return exception.NewError("could not create the outbox claim index", exceptioncontract.Context{"table": instance.tableName, "index": indexName}, createErr)
}

/* ErrClaimLost is answered by a resolution write whose claim fence matched no row: the claim lapsed and the row is another instance's, or already resolved. */
var ErrClaimLost = errors.New("the outbox claim was lost: the row is no longer in flight under this claim token")

/* a fenced write that matched no row changed nothing, so it is not answered as done */
func fencedWriteOutcome(result sql.Result, id int64) error {
    affected, affectedErr := result.RowsAffected()
    if nil != affectedErr {
        return exception.NewError("could not read the rows an outbox resolution write changed", map[string]any{"id": id}, affectedErr)
    }

    if 0 == affected {
        return exception.NewError(ErrClaimLost.Error(), map[string]any{"id": id}, ErrClaimLost)
    }

    return nil
}

/* ErrClaimIndexStale heads the refusal of an index under the claim index's name on other columns, the (transport, status, available_at) an earlier build of this major created, or of one PostgreSQL holds as invalid */
var ErrClaimIndexStale = errors.New("the outbox claim index is on other columns or was left unfinished")

const claimIndexColumnList = "transport, status, id, available_at"

/* an index under the claim index's name is never created again, so one on other columns is refused at boot rather than left to slow every claim */
func (instance *Store) refuseStaleClaimIndex(ctx context.Context, indexName string) error {
    columns, columnsErr := instance.claimIndexColumns(ctx, indexName)
    if nil != columnsErr {
        return columnsErr
    }

    if claimIndexColumnList == columns {
        return instance.refuseInvalidClaimIndex(ctx, indexName)
    }

    return exception.NewError(
        "the outbox claim index is on other columns; drop it, or build it on the claim's columns in a migration, and run EnsureSchema again",
        exceptioncontract.Context{"table": instance.tableName, "index": indexName, "columns": columns, "expectedColumns": claimIndexColumnList},
        ErrClaimIndexStale,
    )
}

/* a CREATE INDEX CONCURRENTLY that failed leaves its index in place, and the planner never reads it */
func (instance *Store) refuseInvalidClaimIndex(ctx context.Context, indexName string) error {
    if dialect.PG != instance.database.Dialect().Name() {
        return nil
    }

    valid := false
    query := "SELECT COALESCE((SELECT indisvalid FROM pg_index JOIN pg_class ON pg_class.oid = pg_index.indexrelid JOIN pg_namespace ON pg_namespace.oid = pg_class.relnamespace WHERE pg_namespace.nspname = current_schema() AND pg_class.relname = ?), false)"
    if scanErr := instance.database.QueryRowContext(ctx, query, indexName).Scan(&valid); nil != scanErr {
        return exception.NewError("could not read the outbox claim index", exceptioncontract.Context{"table": instance.tableName, "index": indexName}, scanErr)
    }

    if true == valid {
        return nil
    }

    return exception.NewError(
        "the outbox claim index is invalid: its CREATE INDEX CONCURRENTLY failed or still runs; wait for it, or REINDEX or drop the index, and run EnsureSchema again",
        exceptioncontract.Context{"table": instance.tableName, "index": indexName},
        ErrClaimIndexStale,
    )
}

func (instance *Store) claimIndexColumns(ctx context.Context, indexName string) (string, error) {
    query := "SELECT COALESCE(GROUP_CONCAT(column_name ORDER BY seq_in_index SEPARATOR ', '), '') FROM information_schema.STATISTICS WHERE table_schema = DATABASE() AND table_name = ? AND index_name = ?"
    if dialect.PG == instance.database.Dialect().Name() {
        query = "SELECT COALESCE((SELECT substring(indexdef from '\\((.*)\\)') FROM pg_indexes WHERE schemaname = current_schema() AND tablename = ? AND indexname = ?), '')"
    }

    columns := ""
    if scanErr := instance.database.QueryRowContext(ctx, query, instance.tableName, indexName).Scan(&columns); nil != scanErr {
        return "", exception.NewError("could not read the outbox claim index", exceptioncontract.Context{"table": instance.tableName, "index": indexName}, scanErr)
    }

    return columns, nil
}

/* Enqueue inserts through executor, the caller's bun.Tx (bunorm.Executor of the unit's runtime), so the row commits with the business write. */
func (instance *Store) Enqueue(runtimeInstance containercontract.Runtime, executor bun.IDB, message any, options EnqueueOptions) error {
    if refuseErr := containercontract.RefuseNilRuntime(runtimeInstance, "outbox.Store.Enqueue"); nil != refuseErr {
        return refuseErr
    }

    if transportErr := validateTransportName(options.Transport, "EnqueueOptions.Transport"); nil != transportErr {
        return transportErr
    }

    if headersErr := melodymessagebus.ValidateHeaders(options.Headers, instance.headerLimits); nil != headersErr {
        return headersErr
    }

    storedHeaders := ""
    if 0 < len(options.Headers) {
        encodedHeaders, encodeHeadersErr := json.Marshal(options.Headers)
        if nil != encodeHeadersErr {
            return exception.NewError("could not encode outbox message headers", nil, encodeHeadersErr)
        }

        storedHeaders = string(encodedHeaders)
    }

    typeName, payload, encodeErr := instance.codec.Encode(message)
    if nil != encodeErr {
        return exception.NewError("could not encode outbox message", nil, encodeErr)
    }

    now := time.Now().UTC()

    row := &Message{
        TypeName:         typeName,
        Payload:          payload,
        Status:           StatusPending,
        Attempts:         0,
        DeliveryAttempts: 0,
        AvailableAt:      now,
        CreatedAt:        now,
        Headers:          storedHeaders,
        Transport:        options.Transport,
    }

    if _, insertErr := executor.NewInsert().Model(row).ModelTableExpr(bareTableExpression, instance.table).Exec(runtimeInstance.Context()); nil != insertErr {
        return exception.NewError("could not enqueue outbox message", nil, instance.withNamedColumnDefect(insertErr))
    }

    return nil
}

/* limitedTo compiles against every bun an application may raise the module to: Limit takes an int up to v1.2 and an int64 from v1.3.0 on */
func limitedTo[Query interface{ Limit(count Count) Query }, Count int | int64](query Query, limit int) Query {
    return query.Limit(Count(limit))
}

/* one select per status, since an IN over both would walk the primary key through the sent history */
func (instance *Store) claimCandidateIds(ctx context.Context, tx bun.Tx, now time.Time, transport string, afterId int64, limit int) ([]int64, error) {
    candidateIds := make([]int64, 0)
    for _, status := range []string{StatusPending, StatusInFlight} {
        statusIds := make([]int64, 0)

        candidates := limitedTo(tx.NewSelect().
            TableExpr("?", instance.table).
            Column("id").
            Where("status = ?", status).
            Where("id > ?", afterId).
            Where("available_at <= ?", now).
            Order("id ASC"), limit)
        if "" == transport {
            candidates = candidates.Where("transport IS NULL")
        } else {
            candidates = candidates.Where("transport = ?", transport)

            /* mysql's default collation reads Orders as orders, and the claim index serves the equality above alone */
            if dialect.MySQL == instance.database.Dialect().Name() {
                candidates = candidates.Where("CAST(transport AS BINARY) = CAST(? AS BINARY)", transport)
            }
        }

        if selectErr := candidates.Scan(ctx, &statusIds); nil != selectErr {
            return nil, selectErr
        }

        candidateIds = append(candidateIds, statusIds...)
    }

    slices.Sort(candidateIds)

    return candidateIds[:min(limit, len(candidateIds))], nil
}

/* ClaimDueMessages claims due rows FOR UPDATE SKIP LOCKED (PostgreSQL, MySQL 8+), hiding them for the visibility timeout; it charges no delivery attempt. */
func (instance *Store) ClaimDueMessages(runtimeInstance containercontract.Runtime, options ClaimOptions) ([]Pending, error) {
    if refuseErr := containercontract.RefuseNilRuntime(runtimeInstance, "outbox.Store.ClaimDueMessages"); nil != refuseErr {
        return nil, refuseErr
    }

    if transportErr := validateTransportName(options.Transport, "ClaimOptions.Transport"); nil != transportErr {
        return nil, transportErr
    }

    ctx := runtimeInstance.Context()

    resolvedLimit, limitErr := bound.Resolve(options.Limit, claimLimitRule)
    if nil != limitErr {
        return nil, limitErr
    }

    resolvedVisibility, visibilityErr := bound.Resolve(options.Visibility, claimVisibilityRule)
    if nil != visibilityErr {
        return nil, visibilityErr
    }

    limit := resolvedLimit.Value
    visibility := resolvedVisibility.Value

    claimToken, tokenErr := newClaimToken()
    if nil != tokenErr {
        return nil, tokenErr
    }

    /* only an allocation hint, capped on its own; the query's LIMIT carries the clamped value */
    rows := make([]Message, 0, min(limit, 1024))

    claimErr := instance.database.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
        /* every time the store writes or compares is in UTC: bun's mysql dialect writes a time's wall clock as it is and the driver reads a DATETIME back as UTC, so a local wall clock would shift the re-judge below by the process's offset */
        now := time.Now().UTC()

        /* a candidate another claim holds is skipped, so one more read past the candidates finds the rows behind them, and a second relay does not answer none while rows wait */
        afterId := int64(0)
        for pass := 0; pass < 2 && len(rows) < limit; pass++ {
            candidateIds, candidatesErr := instance.claimCandidateIds(ctx, tx, now, options.Transport, afterId, limit-len(rows))
            if nil != candidatesErr {
                return candidatesErr
            }

            if 0 == len(candidateIds) {
                break
            }

            /* the rows are locked by primary key alone, since a locking walk of the claim index holds gaps the status update writes into, which deadlocks two claims on mysql; each row is judged again as the lock reads it */
            lockedRows := make([]Message, 0, len(candidateIds))
            for statementIds := range slices.Chunk(candidateIds, maximumStatementIds) {
                statementRows := make([]Message, 0, len(statementIds))
                lockErr := tx.NewSelect().
                    Model(&statementRows).
                    ModelTableExpr(instance.namedRowsExpression(), instance.table).
                    Where("id IN (?)", bun.In(statementIds)).
                    Order("id ASC").
                    For("UPDATE SKIP LOCKED").
                    Scan(ctx)
                if nil != lockErr {
                    return lockErr
                }

                lockedRows = append(lockedRows, statementRows...)
            }

            claimedInPass := 0
            for _, row := range lockedRows {
                if (StatusPending != row.Status && StatusInFlight != row.Status) || true == row.AvailableAt.After(now) {
                    continue
                }

                rows = append(rows, row)
                claimedInPass++
            }

            if claimedInPass == len(candidateIds) {
                break
            }

            afterId = candidateIds[len(candidateIds)-1]
        }

        if 0 == len(rows) {
            return nil
        }

        ids := make([]int64, 0, len(rows))
        for _, row := range rows {
            ids = append(ids, row.Id)
        }

        /* a re-claim overwrites the token, so a stale run's guarded writes match no row */
        for statementIds := range slices.Chunk(ids, maximumStatementIds) {
            _, updateErr := tx.NewUpdate().
                Model((*Message)(nil)).
                ModelTableExpr(instance.namedRowsExpression(), instance.table).
                Set("status = ?", StatusInFlight).
                Set("available_at = ?", now.Add(visibility)).
                Set("claim_token = ?", claimToken).
                Where("id IN (?)", bun.In(statementIds)).
                Exec(ctx)
            if nil != updateErr {
                return updateErr
            }
        }

        return nil
    })
    if nil != claimErr {
        return nil, exception.NewError("could not claim due outbox messages", nil, instance.withSchemaDefect(ctx, claimErr))
    }

    pending := make([]Pending, 0, len(rows))
    for _, row := range rows {
        pending = append(pending, Pending{
            Id:               row.Id,
            TypeName:         row.TypeName,
            Payload:          row.Payload,
            Attempts:         row.Attempts,
            DeliveryAttempts: row.DeliveryAttempts,
            ClaimToken:       claimToken,
            Headers:          row.Headers,
            Transport:        row.Transport,
            Table:            instance.tableName,
        })
    }

    return pending, nil
}

/* bun writes no LIMIT for a non-positive value and narrows to int32, so either would claim the whole table */
func claimLimit(limit int) (int, error) {
    if 0 >= limit {
        return 0, exception.NewError("outbox claim limit must be positive", map[string]any{"limit": limit}, nil)
    }

    if maximumBatchSize < limit {
        return 0, exception.NewError("outbox claim limit is above its maximum", map[string]any{"limit": limit, "maximum": maximumBatchSize}, nil)
    }

    return limit, nil
}

func newClaimToken() (string, error) {
    raw := make([]byte, 16)
    if _, readErr := rand.Read(raw); nil != readErr {
        return "", exception.NewError("could not generate outbox claim token", nil, readErr)
    }

    return base64.RawURLEncoding.EncodeToString(raw), nil
}

/* RecordDeliveryAttempt increments under FOR UPDATE, so a concurrent claimer loses no increment. */
func (instance *Store) RecordDeliveryAttempt(runtimeInstance containercontract.Runtime, id int64, claimToken string, options RecordDeliveryAttemptOptions) (RecordDeliveryAttemptResult, error) {
    if refuseErr := containercontract.RefuseNilRuntime(runtimeInstance, "outbox.Store.RecordDeliveryAttempt"); nil != refuseErr {
        return RecordDeliveryAttemptResult{}, refuseErr
    }

    ctx := runtimeInstance.Context()

    deliveryAttempts := 0
    claimed := false

    recordErr := instance.database.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
        row := new(Message)

        selectErr := tx.NewSelect().
            Model(row).
            ModelTableExpr(aliasedTableExpression, instance.table).
            Column("id", "status", "delivery_attempts", "claim_token").
            Where("id = ?", id).
            For("UPDATE").
            Scan(ctx)
        if true == errors.Is(selectErr, sql.ErrNoRows) {
            return nil
        }
        if nil != selectErr {
            return selectErr
        }

        if StatusInFlight != row.Status || row.ClaimToken != claimToken {
            return nil
        }

        deliveryAttempts = row.DeliveryAttempts + 1
        claimed = true

        _, updateErr := tx.NewUpdate().
            Model((*Message)(nil)).
            ModelTableExpr(aliasedTableExpression, instance.table).
            Set("delivery_attempts = ?", deliveryAttempts).
            Where("id = ?", id).
            Where("status = ?", StatusInFlight).
            Where("claim_token = ?", claimToken).
            Exec(ctx)

        return updateErr
    })
    if nil != recordErr {
        return RecordDeliveryAttemptResult{}, exception.NewError("could not record outbox delivery attempt", map[string]any{"id": id}, recordErr)
    }

    return RecordDeliveryAttemptResult{DeliveryAttempts: deliveryAttempts, Claimed: claimed}, nil
}

/* MarkSent records the send time PruneSent judges; every resolution write is guarded on in-flight and the claim token. */
func (instance *Store) MarkSent(runtimeInstance containercontract.Runtime, id int64, claimToken string, options MarkSentOptions) error {
    if refuseErr := containercontract.RefuseNilRuntime(runtimeInstance, "outbox.Store.MarkSent"); nil != refuseErr {
        return refuseErr
    }

    ctx := runtimeInstance.Context()

    result, updateErr := instance.database.NewUpdate().
        Model((*Message)(nil)).
        ModelTableExpr(aliasedTableExpression, instance.table).
        Set("status = ?", StatusSent).
        Set("sent_at = ?", time.Now().UTC()).
        Where("id = ?", id).
        Where("status = ?", StatusInFlight).
        Where("claim_token = ?", claimToken).
        Exec(ctx)
    if nil != updateErr {
        return exception.NewError("could not mark outbox message sent", map[string]any{"id": id}, updateErr)
    }

    return fencedWriteOutcome(result, id)
}

/* Reschedule hands a claimed row back to pending, charged with options.Attempts or, Uncharged, as never tried. */
func (instance *Store) Reschedule(runtimeInstance containercontract.Runtime, id int64, claimToken string, options RescheduleOptions) error {
    if refuseErr := containercontract.RefuseNilRuntime(runtimeInstance, "outbox.Store.Reschedule"); nil != refuseErr {
        return refuseErr
    }

    if true == options.Uncharged {
        if 0 != options.Attempts {
            return exception.NewError(
                "an uncharged reschedule keeps the row's attempts and takes no attempts count",
                map[string]any{"field": "RescheduleOptions.Attempts", "requires": "RescheduleOptions.Uncharged false"},
                nil,
            )
        }

        return instance.rescheduleUncharged(runtimeInstance.Context(), id, options.AvailableAt, options.LastError, claimToken)
    }

    ctx := runtimeInstance.Context()

    /* guarded on in-flight and the claim token, so a stale run cannot revive a row another instance re-claimed, sent or killed */
    result, updateErr := instance.database.NewUpdate().
        Model((*Message)(nil)).
        ModelTableExpr(aliasedTableExpression, instance.table).
        Set("status = ?", StatusPending).
        Set("attempts = ?", options.Attempts).
        Set("available_at = ?", options.AvailableAt.UTC()).
        Set("last_error = ?", options.LastError).
        Where("id = ?", id).
        Where("status = ?", StatusInFlight).
        Where("claim_token = ?", claimToken).
        Exec(ctx)
    if nil != updateErr {
        return exception.NewError("could not reschedule outbox message", map[string]any{"id": id}, updateErr)
    }

    return fencedWriteOutcome(result, id)
}

func (instance *Store) rescheduleUncharged(ctx context.Context, id int64, availableAt time.Time, lastError string, claimToken string) error {
    result, updateErr := instance.database.NewUpdate().
        Model((*Message)(nil)).
        ModelTableExpr(aliasedTableExpression, instance.table).
        Set("status = ?", StatusPending).
        Set("delivery_attempts = CASE WHEN delivery_attempts > 0 THEN delivery_attempts - 1 ELSE 0 END").
        Set("available_at = ?", availableAt.UTC()).
        Set("last_error = ?", lastError).
        Where("id = ?", id).
        Where("status = ?", StatusInFlight).
        Where("claim_token = ?", claimToken).
        Exec(ctx)
    if nil != updateErr {
        return exception.NewError("could not hand back outbox message uncharged", map[string]any{"id": id}, updateErr)
    }

    return fencedWriteOutcome(result, id)
}

func (instance *Store) MarkDead(runtimeInstance containercontract.Runtime, id int64, claimToken string, options MarkDeadOptions) error {
    if refuseErr := containercontract.RefuseNilRuntime(runtimeInstance, "outbox.Store.MarkDead"); nil != refuseErr {
        return refuseErr
    }

    ctx := runtimeInstance.Context()

    result, updateErr := instance.database.NewUpdate().
        Model((*Message)(nil)).
        ModelTableExpr(aliasedTableExpression, instance.table).
        Set("status = ?", StatusDead).
        Set("attempts = ?", options.Attempts).
        Set("last_error = ?", options.LastError).
        Where("id = ?", id).
        Where("status = ?", StatusInFlight).
        Where("claim_token = ?", claimToken).
        Exec(ctx)
    if nil != updateErr {
        return exception.NewError("could not mark outbox message dead", map[string]any{"id": id}, updateErr)
    }

    return fencedWriteOutcome(result, id)
}

func (instance *Store) ReleaseClaims(runtimeInstance containercontract.Runtime, ids []int64, claimToken string, options ReleaseClaimsOptions) (int, error) {
    if refuseErr := containercontract.RefuseNilRuntime(runtimeInstance, "outbox.Store.ReleaseClaims"); nil != refuseErr {
        return 0, refuseErr
    }

    if "" == claimToken {
        return 0, exception.NewError("outbox claim release token is empty", map[string]any{"field": "claimToken"}, nil)
    }

    if maximumBatchSize < len(ids) {
        return 0, exception.NewError("outbox claim release names more rows than the maximum batch size", map[string]any{"field": "ids", "ids": len(ids), "maximum": maximumBatchSize}, nil)
    }

    if 0 == len(ids) {
        return 0, nil
    }

    ctx := runtimeInstance.Context()
    availableAt := time.Now().UTC()

    return applyPerStatement(ids, func(statementIds []int64) (int, error) {
        result, updateErr := instance.database.NewUpdate().
            Model((*Message)(nil)).
            ModelTableExpr(instance.namedRowsExpression(), instance.table).
            Set("status = ?", StatusPending).
            Set("available_at = ?", availableAt).
            Where("id IN (?)", bun.In(statementIds)).
            Where("status = ?", StatusInFlight).
            Where("claim_token = ?", claimToken).
            Exec(ctx)
        if nil != updateErr {
            return 0, exception.NewError("could not release outbox claims", nil, updateErr)
        }

        return affectedRows(result)
    })
}

func (instance *Store) RequeueDead(runtimeInstance containercontract.Runtime, options RequeueDeadOptions) (int, error) {
    if refuseErr := containercontract.RefuseNilRuntime(runtimeInstance, "outbox.Store.RequeueDead"); nil != refuseErr {
        return 0, refuseErr
    }

    limit, limitErr := maintenanceLimit(options.Limit)
    if nil != limitErr {
        return 0, limitErr
    }

    if limit < len(options.Ids) {
        return 0, exception.NewError("outbox requeue names more rows than its limit", map[string]any{"field": "RequeueDeadOptions.Ids", "ids": len(options.Ids), "limit": limit}, nil)
    }

    ctx := runtimeInstance.Context()

    if 0 < len(options.Ids) {
        ids := make([]int64, 0)
        for statementIds := range slices.Chunk(options.Ids, maximumStatementIds) {
            deadIds := make([]int64, 0, len(statementIds))
            selectErr := instance.database.NewSelect().
                Model((*Message)(nil)).
                ModelTableExpr(aliasedTableExpression, instance.table).
                Column("id").
                Where("status = ?", StatusDead).
                Where("id IN (?)", bun.In(statementIds)).
                Order("id ASC").
                Scan(ctx, &deadIds)
            if nil != selectErr {
                return 0, exception.NewError("could not select dead outbox messages", nil, selectErr)
            }

            ids = append(ids, deadIds...)
        }

        return instance.requeueDeadIds(ctx, ids)
    }

    batchSize, batchSizeErr := maintenanceBatchSize(options.Limit)
    if nil != batchSizeErr {
        return 0, batchSizeErr
    }

    return instance.maintenancePass(
        ctx,
        batchSize,
        func(query *bun.SelectQuery) *bun.SelectQuery {
            return query.Where("status = ?", StatusDead)
        },
        instance.requeueDeadIds,
        "could not select dead outbox messages",
    )
}

func (instance *Store) requeueDeadIds(ctx context.Context, ids []int64) (int, error) {
    availableAt := time.Now().UTC()

    return applyPerStatement(ids, func(statementIds []int64) (int, error) {
        result, updateErr := instance.database.NewUpdate().
            Model((*Message)(nil)).
            ModelTableExpr(instance.namedRowsExpression(), instance.table).
            Set("status = ?", StatusPending).
            Set("attempts = 0").
            Set("delivery_attempts = 0").
            Set("available_at = ?", availableAt).
            Where("id IN (?)", bun.In(statementIds)).
            Where("status = ?", StatusDead).
            Exec(ctx)
        if nil != updateErr {
            return 0, exception.NewError("could not requeue dead outbox messages", nil, updateErr)
        }

        return affectedRows(result)
    })
}

func (instance *Store) PruneSent(runtimeInstance containercontract.Runtime, options PruneSentOptions) (int, error) {
    if refuseErr := containercontract.RefuseNilRuntime(runtimeInstance, "outbox.Store.PruneSent"); nil != refuseErr {
        return 0, refuseErr
    }

    if true == options.SentBefore.IsZero() {
        return 0, exception.NewError("outbox prune cut-off is zero", map[string]any{"field": "PruneSentOptions.SentBefore"}, nil)
    }

    batchSize, batchSizeErr := maintenanceBatchSize(options.Limit)
    if nil != batchSizeErr {
        return 0, batchSizeErr
    }

    return instance.maintenancePass(
        runtimeInstance.Context(),
        batchSize,
        func(query *bun.SelectQuery) *bun.SelectQuery {
            return query.Where("status = ?", StatusSent).Where("sent_at < ?", options.SentBefore.UTC())
        },
        instance.pruneSentIds,
        "could not select sent outbox messages",
    )
}

func (instance *Store) pruneSentIds(ctx context.Context, ids []int64) (int, error) {
    return applyPerStatement(ids, func(statementIds []int64) (int, error) {
        deletion := instance.database.NewDelete().Model((*Message)(nil))
        if dialect.MySQL == instance.database.Dialect().Name() {
            /* mysql admits an index hint only in a delete that names its table in a list */
            deletion = deletion.ModelTableExpr("?TableAlias").TableExpr(instance.namedRowsExpression(), instance.table)
        } else {
            deletion = deletion.ModelTableExpr(aliasedTableExpression, instance.table)
        }

        result, deleteErr := deletion.
            Where("id IN (?)", bun.In(statementIds)).
            Where("status = ?", StatusSent).
            Exec(ctx)
        if nil != deleteErr {
            return 0, exception.NewError("could not prune sent outbox messages", nil, deleteErr)
        }

        return affectedRows(result)
    })
}

/* maximumStatementIds bounds the ids one statement names: past about 35,000 mysql's default range_optimizer_max_mem_size drops the primary key range, and the statement scans and locks the whole table */
const maximumStatementIds = 10000

/* namedRowsExpression is the table of a statement that writes or locks rows by id: where the ids are nearly the whole table, mysql's planner prefers a scan, which waits for rows the statement does not name */
func (instance *Store) namedRowsExpression() string {
    if dialect.MySQL == instance.database.Dialect().Name() {
        return aliasedTableExpression + " FORCE INDEX (PRIMARY)"
    }

    return aliasedTableExpression
}

func applyPerStatement(ids []int64, apply func(statementIds []int64) (int, error)) (int, error) {
    total := 0
    for statementIds := range slices.Chunk(ids, maximumStatementIds) {
        touched, applyErr := apply(statementIds)
        total += touched
        if nil != applyErr {
            return total, applyErr
        }
    }

    return total, nil
}

/* a begun batch runs without the context's cancellation, bounded by MaintenanceBatchTimeout */
func (instance *Store) maintenancePass(
    ctx context.Context,
    batchSize int,
    filter func(query *bun.SelectQuery) *bun.SelectQuery,
    apply func(ctx context.Context, ids []int64) (int, error),
    selectFailure string,
) (int, error) {
    ceiling, ceilingErr := instance.maintenanceCeiling(ctx, filter, selectFailure)
    if nil != ceilingErr {
        return 0, ceilingErr
    }

    total := 0
    var lastId int64
    for 0 < ceiling {
        if contextErr := ctx.Err(); nil != contextErr {
            return total, exception.NewError("outbox maintenance pass interrupted", map[string]any{"lastId": lastId, "ceiling": ceiling}, contextErr)
        }

        touched, ids, batchErr := instance.maintenanceBatch(ctx, batchSize, lastId, ceiling, filter, apply, selectFailure)
        total += touched
        if nil != batchErr {
            return total, batchErr
        }

        if 0 == len(ids) {
            break
        }

        lastId = ids[len(ids)-1]

        if nil != instance.maintenanceBatchDone {
            instance.maintenanceBatchDone()
        }

        if batchSize > len(ids) || ceiling <= lastId {
            break
        }
    }

    return total, nil
}

/* maintenanceCeiling reads the pass's highest id under MaintenanceBatchTimeout as a batch does, the run's cancellation kept, since the status filter alone may walk the whole table */
func (instance *Store) maintenanceCeiling(ctx context.Context, filter func(query *bun.SelectQuery) *bun.SelectQuery, selectFailure string) (int64, error) {
    ceilingContext := ctx
    if false == instance.maintenanceBatchTimeout.Unlimited {
        var cancel context.CancelFunc
        ceilingContext, cancel = context.WithTimeout(ctx, instance.maintenanceBatchTimeout.Value)
        defer cancel()
    }

    var ceiling int64
    ceilingErr := filter(instance.database.NewSelect().
        Model((*Message)(nil)).
        ModelTableExpr(aliasedTableExpression, instance.table).
        ColumnExpr("COALESCE(MAX(id), 0)")).
        Scan(ceilingContext, &ceiling)
    if nil != ceilingErr {
        if nil == ctx.Err() {
            return 0, instance.maintenanceBatchFailure(ceilingContext, exception.NewError(selectFailure, nil, ceilingErr))
        }

        return 0, exception.NewError(selectFailure, nil, ceilingErr)
    }

    return ceiling, nil
}

func (instance *Store) maintenanceBatch(
    ctx context.Context,
    batchSize int,
    lastId int64,
    ceiling int64,
    filter func(query *bun.SelectQuery) *bun.SelectQuery,
    apply func(ctx context.Context, ids []int64) (int, error),
    selectFailure string,
) (int, []int64, error) {
    batchContext := context.WithoutCancel(ctx)
    if false == instance.maintenanceBatchTimeout.Unlimited {
        var cancel context.CancelFunc
        batchContext, cancel = context.WithTimeout(batchContext, instance.maintenanceBatchTimeout.Value)
        defer cancel()
    }

    ids := make([]int64, 0)
    selectErr := limitedTo(filter(instance.database.NewSelect().
        Model((*Message)(nil)).
        ModelTableExpr(aliasedTableExpression, instance.table).
        Column("id").
        Where("id > ?", lastId).
        Where("id <= ?", ceiling)).
        Order("id ASC"), batchSize).
        Scan(batchContext, &ids)
    if nil != selectErr {
        return 0, nil, instance.maintenanceBatchFailure(batchContext, exception.NewError(selectFailure, nil, selectErr))
    }

    if 0 == len(ids) {
        return 0, ids, nil
    }

    if nil != instance.maintenanceBatchSelected {
        instance.maintenanceBatchSelected()
    }

    touched, applyErr := apply(batchContext, ids)
    if nil != applyErr {
        return touched, ids, instance.maintenanceBatchFailure(batchContext, applyErr)
    }

    return touched, ids, nil
}

/* the batch context carries no cancellation, so its error is the batch's own timeout; a driver's network deadline can fail the statement before the context marks itself done, so a passed deadline counts too */
func (instance *Store) maintenanceBatchFailure(batchContext context.Context, cause error) error {
    if nil == batchContext.Err() && false == maintenanceDeadlinePassed(batchContext) {
        return cause
    }

    return exception.NewError(
        "outbox maintenance batch exceeded its timeout",
        map[string]any{"bound": storeMaintenanceBatchTimeoutRule.Name, "timeout": instance.maintenanceBatchTimeout.Value.String()},
        cause,
    )
}

func maintenanceDeadlinePassed(batchContext context.Context) bool {
    deadline, hasDeadline := batchContext.Deadline()
    if false == hasDeadline {
        return false
    }

    return false == time.Now().Before(deadline)
}

func maintenanceLimit(limit bound.Count) (int, error) {
    return resolveMaintenanceLimit(limit, maximumBatchSize)
}

func maintenanceBatchSize(limit bound.Count) (int, error) {
    return resolveMaintenanceLimit(limit, DefaultMaintenanceBatchSize)
}

/* left out and 0 both take the default, as the command's --limit 0 always has */
func resolveMaintenanceLimit(limit bound.Count, defaultLimit int) (int, error) {
    if true == limit.IsUnlimited() {
        return 0, exception.NewError("outbox maintenance limit may not be unlimited", map[string]any{"maximum": maximumBatchSize}, nil)
    }

    value, isSet := limit.Value()
    if false == isSet || 0 == value {
        return defaultLimit, nil
    }

    return claimLimit(value)
}

func affectedRows(result sql.Result) (int, error) {
    affected, affectedErr := result.RowsAffected()
    if nil != affectedErr {
        return 0, exception.NewError("could not read the outbox rows affected", nil, affectedErr)
    }

    return int(affected), nil
}

var _ Repository = (*Store)(nil)
