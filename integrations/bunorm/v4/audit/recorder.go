package audit

import (
    "context"
    "encoding/json"
    "time"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

/* RecorderConfig declares the recorder's registry, storage ownership and dead-letter logger; see the README. */
type RecorderConfig struct {
    Registry    *Registry
    OwnsStorage bool
    Logger      loggingcontract.Logger
}

/* NewRecorder builds a recorder over the storage; a recorder built over an AsyncStorage sets OwnsStorage. */
func NewRecorder(storage Storage, config RecorderConfig) *Recorder {
    if true == exception.IsNil(storage) {
        exception.Panic(exception.NewError("audit storage is nil", nil, nil))
    }

    logger := resolveAuditLogger(config.Logger, "audit recorder", "RecorderConfig.Logger")

    /* an owned storage is closed through CloseWithContext alone, so one carrying a plain Close would be leaked by the recorder's close */
    if true == config.OwnsStorage && true == storageCarriesOnlyPlainClose(storage) {
        exception.Panic(exception.NewError(
            "an owned audit storage carries Close without CloseWithContext; give it CloseWithContext, or close it yourself and leave OwnsStorage off",
            map[string]any{"field": "RecorderConfig.OwnsStorage"},
            nil,
        ))
    }

    registry := config.Registry
    if nil == registry {
        registry = NewRegistry(RegistryConfig{})
    }

    return &Recorder{
        storage:     storage,
        registry:    registry,
        ownsStorage: config.OwnsStorage,
        logger:      logger,
    }
}

func storageCarriesOnlyPlainClose(storage Storage) bool {
    _, carriesPlainClose := storage.(interface{ Close() error })
    _, carriesContextClose := storage.(interface {
        CloseWithContext(closeContext context.Context) error
    })

    return true == carriesPlainClose && false == carriesContextClose
}

/* Recorder writes an audit entry inside the caller's bun transaction, carried by the context of the runtime it is given. */
type Recorder struct {
    storage     Storage
    registry    *Registry
    ownsStorage bool
    logger      loggingcontract.Logger
}

func (instance *Recorder) Registry() *Registry {
    return instance.registry
}

/* CloseWithContext closes the storage this recorder owns, nil when it owns none; see the README. */
func (instance *Recorder) CloseWithContext(closeContext context.Context) error {
    if false == instance.ownsStorage {
        return nil
    }

    contextCloseable, isContextCloseable := instance.storage.(interface {
        CloseWithContext(closeContext context.Context) error
    })
    if false == isContextCloseable {
        return nil
    }

    /* a nil context means no deadline, as for the manager, so the storage is never handed one */
    if nil == closeContext {
        closeContext = context.Background()
    }

    return contextCloseable.CloseWithContext(closeContext)
}

/* RecordOptions is what one RecordInsert, RecordUpdate or RecordDelete is asked beside the entry; empty today. */
type RecordOptions struct{}

func (instance *Recorder) RecordInsert(runtimeInstance containercontract.Runtime, entity string, entityId string, after any, options RecordOptions) error {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "audit.Recorder.RecordInsert"); nil != nilErr {
        return nilErr
    }

    return instance.record(runtimeInstance, OperationInsert, entity, entityId, nil, after, nil)
}

func (instance *Recorder) RecordUpdate(runtimeInstance containercontract.Runtime, entity string, entityId string, before any, after any, options RecordOptions) error {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "audit.Recorder.RecordUpdate"); nil != nilErr {
        return nilErr
    }

    return instance.record(runtimeInstance, OperationUpdate, entity, entityId, before, after, nil)
}

func (instance *Recorder) RecordDelete(runtimeInstance containercontract.Runtime, entity string, entityId string, before any, options RecordOptions) error {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "audit.Recorder.RecordDelete"); nil != nilErr {
        return nilErr
    }

    return instance.record(runtimeInstance, OperationDelete, entity, entityId, before, nil, nil)
}

func (instance *Recorder) record(
    runtimeInstance containercontract.Runtime,
    operation string,
    entity string,
    entityId string,
    before any,
    after any,
    unwrittenPaths map[string][]int,
) error {
    ctx := runtimeInstance.Context()

    if beforeType, afterType, disagree := changeSidesDisagree(before, after); true == disagree {
        return exception.NewError(
            "the audit before and after values are of different types",
            map[string]any{"entity": entity, "operation": operation, "beforeType": beforeType.String(), "afterType": afterType.String()},
            nil,
        )
    }

    ignoredFields := instance.registry.ignoredFieldsFor(entity)
    changes := changeSetWithIgnore(before, after, ignoredFields, instance.registry.encryptedColumnsUnmasked, unwrittenPaths)

    payload, marshalErr := json.Marshal(changes)
    if nil != marshalErr {
        return exception.NewError("could not encode the audit change-set", map[string]any{"entity": entity}, marshalErr)
    }

    journalPayload := []byte{}
    if true == instance.registry.encryptedColumnsUnmasked {
        journalPayload, marshalErr = json.Marshal(changeSetWithIgnore(before, after, ignoredFields, false, unwrittenPaths))
        if nil != marshalErr {
            return exception.NewError("could not encode the audit change-set", map[string]any{"entity": entity}, marshalErr)
        }
    }

    entry := Entry{
        TransactionId: transactionIdFromContext(ctx),
        Entity:        entity,
        EntityId:      entityId,
        Operation:     operation,
        Changes:       string(payload),
        Actor:         ActorFromContext(ctx),
        CreatedAt:     time.Now(),

        journalChanges: string(journalPayload),
    }

    table := instance.registry.tableFor(entity)

    if saveErr := instance.storage.Save(runtimeInstance, table, []Entry{entry}, SaveOptions{}); false == exception.IsNil(saveErr) {
        /* a refusal the async storage journaled through this recorder's own logger is skipped, so no entry is journaled twice in one journal; any other refusal, sentinel or not, is dead-lettered here once */
        if false == journaledThrough(saveErr, instance.deadLetterLogger()) {
            instance.deadLetter(table, entry, saveErr)
        }

        return saveErr
    }

    return nil
}

func (instance *Recorder) deadLetterLogger() loggingcontract.Logger {
    return instance.logger
}

func (instance *Recorder) deadLetter(table string, entry Entry, saveErr error) {
    logger := instance.deadLetterLogger()

    if nil == logger {
        return
    }

    /* the journaled change-set is masked whatever EncryptedColumnsUnmasked says, and on a transaction's path it may never have been committed */
    logger.Error("audit entry could not be stored; dead-lettering", exception.LogContext(saveErr, exception.LogContextOptions{
        Extra: map[string]any{
            "table":         table,
            "entity":        entry.Entity,
            "entityId":      entry.EntityId,
            "operation":     entry.Operation,
            "changes":       entry.deadLetterChanges(),
            "actor":         entry.Actor,
            "transactionId": entry.TransactionId,
            "createdAt":     entry.CreatedAt,
        },
    }))
}
