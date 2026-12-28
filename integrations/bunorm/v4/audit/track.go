package audit

import (
    "context"
    "errors"
    "fmt"
    "reflect"
    "strings"

    "github.com/precision-soft/melody/integrations/bunorm/v4/internal/transactioncontext"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect/feature"
    "github.com/uptrace/bun/schema"
)

func NewTracker(database *bun.DB, recorder *Recorder) *Tracker {
    if nil == database {
        exception.Panic(exception.NewError("audit tracker database is nil", nil, nil))
    }

    if nil == recorder {
        exception.Panic(exception.NewError("audit tracker recorder is nil", nil, nil))
    }

    return &Tracker{database: database, recorder: recorder}
}

/* Tracker runs a bun write and records it in one transaction, its doors on the caller's runtime for the reason Recorder gives. */
type Tracker struct {
    database *bun.DB
    recorder *Recorder
}

/* TrackOptions is what one Insert, Update or Delete is asked beside the write; empty today. */
type TrackOptions struct{}

/* Insert runs the insert and records it; a model that is a pointer to a slice records one entry per row with the row's own identifier, so a caller-supplied identifier, which cannot name several rows, is refused beside it before anything is written. */
func (instance *Tracker) Insert(runtimeInstance containercontract.Runtime, entity string, entityId string, model any, options TrackOptions) error {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "audit.Tracker.Insert"); nil != nilErr {
        return nilErr
    }

    rows, isSlice := sliceRowsOf(model)
    if true == isSlice && "" != entityId {
        return exception.NewError("audited insert of several rows takes no caller-supplied identifier; each row records its own primary key", map[string]any{"entity": entity, "entityId": entityId}, nil)
    }

    return instance.runInTransaction(runtimeInstance, entity, OperationInsert, func(ctx context.Context, transaction bun.IDB) error {
        if insertErr := insertModel(ctx, transaction, instance.database, model, rows, isSlice); nil != insertErr {
            return exception.NewError("audited insert failed", map[string]any{"entity": entity}, insertErr)
        }

        recordRuntime := runtime.WithContext(runtimeInstance, withTransactionForDatabase(ctx, transaction, instance.database))

        if false == isSlice {
            /* an autoincrement key is known only after the insert */
            return instance.recorder.RecordInsert(recordRuntime, entity, instance.resolveEntityId(entityId, model), model, RecordOptions{})
        }

        for index := 0; index < rows.Len(); index++ {
            row := rows.Index(index)
            if reflect.Pointer != row.Kind() {
                row = row.Addr()
            }

            if recordErr := instance.recorder.RecordInsert(recordRuntime, entity, entityIdFromModel(instance.database, row.Interface()), row.Interface(), RecordOptions{}); nil != recordErr {
                return recordErr
            }
        }

        return nil
    })
}

const bulkInsertSavepoint = "melody_audit_bulk_insert"

/* without a RETURNING clause bun numbers a slice's rows upward from the last insert id, over the keys the caller set and past the server's increment */
func insertModel(ctx context.Context, transaction bun.IDB, database *bun.DB, model any, rows reflect.Value, isSlice bool) error {
    rowValues, primaryKey := bulkRowsNumberedByBun(database, rows, isSlice)
    if nil == primaryKey {
        _, insertErr := transaction.NewInsert().Model(model).Exec(ctx)

        return insertErr
    }

    /* bun scans the id through a pointer key, so the pointee is kept beside the pointer */
    identifiers := make([]reflect.Value, len(rowValues))
    pointees := make([]reflect.Value, len(rowValues))
    isEveryKeySet := true
    for index, row := range rowValues {
        if true == primaryKey.HasZeroValue(row) {
            isEveryKeySet = false
        }

        identifiers[index] = reflect.New(primaryKey.StructField.Type).Elem()
        identifiers[index].Set(primaryKey.Value(row))

        if identifier := identifiers[index]; reflect.Pointer == identifier.Kind() && false == identifier.IsNil() {
            pointees[index] = reflect.New(identifier.Type().Elem()).Elem()
            pointees[index].Set(identifier.Elem())
        }
    }

    restoreIdentifiers := func() {
        for index, row := range rowValues {
            primaryKey.Value(row).Set(identifiers[index])

            if true == pointees[index].IsValid() {
                identifiers[index].Elem().Set(pointees[index])
            }
        }
    }

    if true == isEveryKeySet {
        _, insertErr := transaction.NewInsert().Model(model).Exec(ctx)
        restoreIdentifiers()

        return insertErr
    }

    if _, savepointErr := transaction.ExecContext(ctx, "SAVEPOINT "+bulkInsertSavepoint); nil != savepointErr {
        return savepointErr
    }

    for _, row := range rowValues {
        if _, insertErr := transaction.NewInsert().Model(row.Addr().Interface()).Exec(ctx); nil != insertErr {
            restoreIdentifiers()

            _, rollbackErr := transaction.ExecContext(context.WithoutCancel(ctx), "ROLLBACK TO SAVEPOINT "+bulkInsertSavepoint)

            return errors.Join(insertErr, rollbackErr)
        }
    }

    _, releaseErr := transaction.ExecContext(ctx, "RELEASE SAVEPOINT "+bulkInsertSavepoint)

    return releaseErr
}

func bulkRowsNumberedByBun(database *bun.DB, rows reflect.Value, isSlice bool) ([]reflect.Value, *schema.Field) {
    if false == isSlice || 2 > rows.Len() || true == database.HasFeature(feature.Returning) || true == database.HasFeature(feature.Output) {
        return nil, nil
    }

    rowValues := make([]reflect.Value, 0, rows.Len())
    for index := 0; index < rows.Len(); index++ {
        row := reflect.Indirect(rows.Index(index))
        if reflect.Struct != row.Kind() {
            return nil, nil
        }

        rowValues = append(rowValues, row)
    }

    table := database.Table(rowValues[0].Type())
    if nil == table || 1 != len(table.PKs) || false == table.PKs[0].AutoIncrement {
        return nil, nil
    }

    return rowValues, table.PKs[0]
}

func sliceRowsOf(model any) (reflect.Value, bool) {
    value := reflect.ValueOf(model)
    if reflect.Pointer != value.Kind() || true == value.IsNil() || reflect.Slice != value.Elem().Kind() {
        return reflect.Value{}, false
    }

    return value.Elem(), true
}

/* joins a unit's transaction on the Tracker's database through the rule of bunorm.Executor and refuses a caller-made WithDatabase binding, which would deadlock on the pool */
func (instance *Tracker) runInTransaction(runtimeInstance containercontract.Runtime, entity string, operation string, unitOfWork func(ctx context.Context, transaction bun.IDB) error) error {
    ctx := runtimeInstance.Context()

    if true == transactioncontext.BoundByHand(ctx) {
        return exception.NewError(
            "audit tracker refuses a context bound with WithDatabase: the tracker owns its own transaction, and running it inside the caller's would deadlock the pool — record through Recorder.Record* to join an existing transaction",
            map[string]any{"entity": entity, "operation": operation},
            nil,
        )
    }

    if bound, isJoined := transactioncontext.TransactionOf(ctx, instance.database); true == isJoined {
        return unitOfWork(ctx, transactioncontext.ExecutorFor(bound, instance.database))
    }

    var unitErr error

    transactionErr := instance.database.RunInTx(ctx, nil, func(ctx context.Context, transaction bun.Tx) error {
        unitErr = unitOfWork(ctx, transaction)

        return unitErr
    })

    if nil == transactionErr {
        return nil
    }

    /* errors.Is, not ==: a non-comparable error type makes == panic */
    if nil != unitErr && true == exception.ChainIs(transactionErr, unitErr) {
        return transactionErr
    }

    return exception.NewError("audited write transaction failed", map[string]any{"entity": entity, "operation": operation}, transactionErr)
}

func (instance *Tracker) Update(runtimeInstance containercontract.Runtime, entity string, entityId string, model any, options TrackOptions) error {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "audit.Tracker.Update"); nil != nilErr {
        return nilErr
    }

    return instance.runInTransaction(runtimeInstance, entity, OperationUpdate, func(ctx context.Context, transaction bun.IDB) error {
        before, cloneErr := beforeImageModel(instance.database, model)
        if nil != cloneErr {
            return cloneErr
        }

        if selectErr := transaction.NewSelect().Model(before).WherePK().For("UPDATE").Scan(ctx); nil != selectErr {
            return exception.NewError("audited update could not load the current row", map[string]any{"entity": entity}, selectErr)
        }

        if _, updateErr := transaction.NewUpdate().Model(model).WherePK().Exec(ctx); nil != updateErr {
            return exception.NewError("audited update failed", map[string]any{"entity": entity}, updateErr)
        }

        return instance.recorder.record(runtime.WithContext(runtimeInstance, withTransactionForDatabase(ctx, transaction, instance.database)), OperationUpdate, entity, instance.resolveEntityId(entityId, model), before, model, skipUpdatePaths(instance.database, before))
    })
}

/* skipUpdatePaths answers the columns the UPDATE leaves out, so the entry never records a value the row does not take */
func skipUpdatePaths(database *bun.DB, model any) map[string][]int {
    paths := map[string][]int{}

    for _, field := range database.Table(reflect.TypeOf(model).Elem()).DataFields {
        if true == field.SkipUpdate() {
            paths[indexPathKey(field.Index)] = field.Index
        }
    }

    return paths
}

/* Delete records the identifier, the actor and the time of a delete, never the passed model's other fields, which the caller usually leaves zero. An entity whose deleted contents must be recoverable opts into CaptureDeleteBeforeImage. */
func (instance *Tracker) Delete(runtimeInstance containercontract.Runtime, entity string, entityId string, model any, options TrackOptions) error {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "audit.Tracker.Delete"); nil != nilErr {
        return nilErr
    }

    return instance.runInTransaction(runtimeInstance, entity, OperationDelete, func(ctx context.Context, transaction bun.IDB) error {
        var before any

        if true == instance.recorder.registry.capturesDeleteBeforeImageFor(entity) {
            captured, cloneErr := beforeImageModel(instance.database, model)
            if nil != cloneErr {
                return cloneErr
            }

            if selectErr := transaction.NewSelect().Model(captured).WherePK().For("UPDATE").Scan(ctx); nil != selectErr {
                return exception.NewError("audited delete could not load the row it is about to delete", map[string]any{"entity": entity}, selectErr)
            }

            before = captured
        }

        result, deleteErr := transaction.NewDelete().Model(model).WherePK().Exec(ctx)
        if nil != deleteErr {
            return exception.NewError("audited delete failed", map[string]any{"entity": entity}, deleteErr)
        }

        /* a delete that matched no row is not recorded; a driver that cannot report the count is trusted */
        if affected, affectedErr := result.RowsAffected(); nil == affectedErr && 0 == affected {
            return nil
        }

        return instance.recorder.RecordDelete(runtime.WithContext(runtimeInstance, withTransactionForDatabase(ctx, transaction, instance.database)), entity, instance.resolveEntityId(entityId, model), before, RecordOptions{})
    })
}

func (instance *Tracker) resolveEntityId(entityId string, model any) string {
    if "" != entityId {
        return entityId
    }

    return entityIdFromModel(instance.database, model)
}

func entityIdFromModel(database *bun.DB, model any) string {
    value := reflect.ValueOf(model)
    if reflect.Pointer != value.Kind() || true == value.IsNil() {
        return ""
    }

    structValue := value.Elem()
    if reflect.Struct != structValue.Kind() {
        return ""
    }

    table := database.Table(structValue.Type())
    if nil == table || 0 == len(table.PKs) {
        return ""
    }

    parts := make([]string, 0, len(table.PKs))
    for _, primaryKey := range table.PKs {
        fieldValue, fieldErr := structValue.FieldByIndexErr(primaryKey.StructField.Index)
        if nil != fieldErr {
            return ""
        }

        for reflect.Pointer == fieldValue.Kind() {
            if true == fieldValue.IsNil() {
                return ""
            }
            fieldValue = fieldValue.Elem()
        }

        if false == fieldValue.IsValid() {
            return ""
        }

        part := fmt.Sprintf("%v", fieldValue.Interface())
        /* a single part cannot make the join ambiguous, so it is never escaped */
        if 1 < len(table.PKs) {
            part = escapeEntityIdPart(part)
        }

        parts = append(parts, part)
    }

    return strings.Join(parts, ":")
}

func escapeEntityIdPart(part string) string {
    part = strings.ReplaceAll(part, `\`, `\\`)

    return strings.ReplaceAll(part, ":", `\:`)
}

/* the primary key alone: a field carried over from the new model would survive the read where a column decodes into what is there */
func beforeImageModel(database *bun.DB, model any) (any, error) {
    value := reflect.ValueOf(model)
    if reflect.Pointer != value.Kind() || true == value.IsNil() || reflect.Struct != value.Elem().Kind() {
        return nil, exception.NewError("audited model must be a non-nil pointer to a struct", nil, nil)
    }

    source := value.Elem()
    image := reflect.New(source.Type())

    for _, primaryKeyField := range database.Table(source.Type()).PKs {
        /* bun's Value allocates a nil embedded pointer on the way, which would write into the caller's model */
        sourceValue, fieldErr := source.FieldByIndexErr(primaryKeyField.Index)
        if nil != fieldErr {
            continue
        }

        /* the read scans through a pointer key, so a shared pointee would rewrite the caller's key */
        if reflect.Pointer == sourceValue.Kind() && false == sourceValue.IsNil() {
            copied := reflect.New(sourceValue.Elem().Type())
            copied.Elem().Set(sourceValue.Elem())
            primaryKeyField.Value(image.Elem()).Set(copied)

            continue
        }

        primaryKeyField.Value(image.Elem()).Set(sourceValue)
    }

    return image.Interface(), nil
}
