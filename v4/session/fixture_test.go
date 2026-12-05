package session

import (
    "context"
    "errors"
    "fmt"
    "os"
    "sync"
    "syscall"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/clock"
    clockcontract "github.com/precision-soft/melody/v4/clock/contract"
    container "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    runtime "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    sessioncontract "github.com/precision-soft/melody/v4/session/contract"
)

func assertSessionFieldPanic(t *testing.T, expectedMessage string, expectedField string, callback func()) {
    t.Helper()

    defer func() {
        t.Helper()

        recoveredErr, isError := recover().(error)
        if false == isError || expectedMessage != recoveredErr.Error() {
            t.Fatalf("expected %q to be refused, got %v", expectedMessage, recoveredErr)
        }

        if expectedField != exception.LogContext(recoveredErr, exception.LogContextOptions{})["field"] {
            t.Fatalf("expected the refusal to name %s, got %v", expectedField, exception.LogContext(recoveredErr, exception.LogContextOptions{}))
        }
    }()

    callback()
}

type foreignSession struct {
    id       string
    values   map[string]any
    modified bool
    cleared  bool
}

func (instance *foreignSession) Id() string { return instance.id }

func (instance *foreignSession) Get(key string) any { return instance.values[key] }

func (instance *foreignSession) String(key string) string {
    value, _ := instance.values[key].(string)

    return value
}

func (instance *foreignSession) Set(key string, value any) {
    instance.values[key] = value
    instance.modified = true
}

func (instance *foreignSession) Has(key string) bool {
    _, exists := instance.values[key]

    return exists
}

func (instance *foreignSession) Delete(key string) { delete(instance.values, key) }

func (instance *foreignSession) Clear() { instance.cleared = true }

func (instance *foreignSession) All() map[string]any {
    values := make(map[string]any, len(instance.values))
    for key, value := range instance.values {
        values[key] = value
    }

    return values
}

func (instance *foreignSession) IsModified() bool { return instance.modified }

func (instance *foreignSession) IsCleared() bool { return instance.cleared }

func (instance *foreignSession) Snapshot() (map[string]any, bool, bool) {
    return instance.All(), instance.modified, instance.cleared
}

const refusingCharacterDevice = "/dev/zero"

func mustSession(sessionInstance sessioncontract.Session, sessionErr error) sessioncontract.Session {
    if nil != sessionErr {
        panic(sessionErr)
    }

    return sessionInstance
}

func (instance *Manager) isTombstoned(sessionId string) bool {
    instance.tombstoneMutex.Lock()
    defer instance.tombstoneMutex.Unlock()

    return instance.isTombstonedLocked(sessionId)
}

type contextlessSessionRuntime struct {
    containercontract.Runtime
}

func (instance *contextlessSessionRuntime) Context() context.Context {
    return nil
}

const refusedRuntimeMessage = "the runtime is nil or carries no context"

func refusedSessionRuntimes() []containercontract.Runtime {
    var typedNil *contextlessSessionRuntime

    return []containercontract.Runtime{nil, typedNil, &contextlessSessionRuntime{}}
}

func cancelledContext() context.Context {
    ctx, cancel := context.WithCancel(context.Background())
    cancel()

    return ctx
}

type contextBlockingStorage struct {
    inner       *InMemoryStorage
    blockLoad   bool
    blockSave   bool
    blockDelete bool
    entered     chan string
    mutex       sync.Mutex
    doors       []string
}

func newContextBlockingStorage() *contextBlockingStorage {
    return &contextBlockingStorage{
        inner:   NewInMemoryStorage(InMemoryStorageConfig{}),
        entered: make(chan string, 16),
    }
}

func (instance *contextBlockingStorage) record(door string) {
    instance.mutex.Lock()
    instance.doors = append(instance.doors, door)
    instance.mutex.Unlock()
}

func (instance *contextBlockingStorage) recordedDoors() []string {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return append([]string{}, instance.doors...)
}

func (instance *contextBlockingStorage) block(ctx context.Context, door string) error {
    instance.entered <- door
    <-ctx.Done()

    return ctx.Err()
}

func (instance *contextBlockingStorage) Load(runtimeInstance containercontract.Runtime, sessionId string) (map[string]any, bool, error) {
    ctx := runtimeInstance.Context()
    instance.record("Load")

    if true == instance.blockLoad {
        return nil, false, instance.block(ctx, "Load")
    }

    return instance.inner.Load(runtimeInstance, sessionId)
}

func (instance *contextBlockingStorage) Save(runtimeInstance containercontract.Runtime, sessionId string, data map[string]any, ttl bound.Duration) error {
    ctx := runtimeInstance.Context()
    instance.record("Save")

    if true == instance.blockSave {
        return instance.block(ctx, "Save")
    }

    return instance.inner.Save(runtimeInstance, sessionId, data, ttl)
}

func (instance *contextBlockingStorage) Delete(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.DeleteOptions) error {
    ctx := runtimeInstance.Context()
    instance.record("Delete")

    if true == instance.blockDelete {
        return instance.block(ctx, "Delete")
    }

    return instance.inner.Delete(runtimeInstance, sessionId, options)
}

func (instance *contextBlockingStorage) CloseWithContext(closeContext context.Context) error {
    return instance.inner.CloseWithContext(closeContext)
}

type contextRecordingStorage struct {
    inner    *InMemoryStorage
    mutex    sync.Mutex
    contexts map[string][]context.Context
}

func newContextRecordingStorage() *contextRecordingStorage {
    return &contextRecordingStorage{
        inner:    NewInMemoryStorage(InMemoryStorageConfig{}),
        contexts: make(map[string][]context.Context),
    }
}

func (instance *contextRecordingStorage) record(door string, ctx context.Context) {
    instance.mutex.Lock()
    instance.contexts[door] = append(instance.contexts[door], ctx)
    instance.mutex.Unlock()
}

func (instance *contextRecordingStorage) recorded(door string) []context.Context {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return append([]context.Context{}, instance.contexts[door]...)
}

func (instance *contextRecordingStorage) Load(runtimeInstance containercontract.Runtime, sessionId string) (map[string]any, bool, error) {
    ctx := runtimeInstance.Context()
    instance.record("Load", ctx)

    return instance.inner.Load(runtimeInstance, sessionId)
}

func (instance *contextRecordingStorage) Save(runtimeInstance containercontract.Runtime, sessionId string, data map[string]any, ttl bound.Duration) error {
    ctx := runtimeInstance.Context()
    instance.record("Save", ctx)

    return instance.inner.Save(runtimeInstance, sessionId, data, ttl)
}

func (instance *contextRecordingStorage) Delete(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.DeleteOptions) error {
    ctx := runtimeInstance.Context()
    instance.record("Delete", ctx)

    return instance.inner.Delete(runtimeInstance, sessionId, options)
}

func (instance *contextRecordingStorage) CloseWithContext(closeContext context.Context) error {
    return instance.inner.CloseWithContext(closeContext)
}

var _ sessioncontract.Storage = (*contextBlockingStorage)(nil)
var _ sessioncontract.Storage = (*contextRecordingStorage)(nil)

type storageFactory func(t *testing.T, clockInstance clockcontract.Clock) sessioncontract.Storage

const contractTestSessionId = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func closedStorage(t *testing.T, factory storageFactory) sessioncontract.Storage {
    t.Helper()

    storage := factory(t, clock.NewSystemClock())
    if closeErr := storage.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    return storage
}

func requireErrorMessage(t *testing.T, err error, expected string) {
    t.Helper()

    if nil == err || expected != err.Error() {
        t.Fatalf("expected %q, got %v", expected, err)
    }
}

func assertEveryStorageDoorRefusesAnAbsentRuntimeFirst(t *testing.T, factory storageFactory) {
    storage := closedStorage(t, factory)

    for _, refused := range refusedSessionRuntimes() {
        _, _, loadErr := storage.Load(refused, "")
        requireErrorMessage(t, loadErr, refusedRuntimeMessage)

        requireErrorMessage(t, storage.Save(refused, "", map[string]any{}, bound.Duration{}), refusedRuntimeMessage)

        requireErrorMessage(t, storage.Delete(refused, "", sessioncontract.DeleteOptions{}), refusedRuntimeMessage)
    }
}

func assertStorageAnswersADoneContextBeforeTheStoreIsTouched(t *testing.T, factory storageFactory) {
    storage := factory(t, clock.NewSystemClock())
    defer storage.CloseWithContext(context.Background())

    saveErr := storage.Save(sessionRuntimeUnder(cancelledContext()), contractTestSessionId, map[string]any{"a": 1}, bound.Of(time.Hour))
    if false == errors.Is(saveErr, context.Canceled) || true == exception.IsInfrastructureFailure(saveErr) {
        t.Fatalf("expected the bare context error, got %v", saveErr)
    }

    if _, exists, _ := storage.Load(sessionRuntime(), contractTestSessionId); true == exists {
        t.Fatalf("expected a save under a done context to store nothing")
    }

    if seedErr := storage.Save(sessionRuntime(), contractTestSessionId, map[string]any{"a": 1}, bound.Of(time.Hour)); nil != seedErr {
        t.Fatalf("unexpected seed error: %v", seedErr)
    }

    if deleteErr := storage.Delete(sessionRuntimeUnder(cancelledContext()), contractTestSessionId, sessioncontract.DeleteOptions{}); false == errors.Is(deleteErr, context.Canceled) {
        t.Fatalf("expected the delete to answer the context error, got %v", deleteErr)
    }

    if _, exists, _ := storage.Load(sessionRuntime(), contractTestSessionId); false == exists {
        t.Fatalf("expected a delete under a done context to leave the entry")
    }

    data, exists, loadErr := storage.Load(sessionRuntimeUnder(cancelledContext()), contractTestSessionId)
    if nil != data || true == exists || false == errors.Is(loadErr, context.Canceled) {
        t.Fatalf("expected nil, false and the context error, got %v, %v and %v", data, exists, loadErr)
    }

    deadlineContext, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
    defer cancel()

    if _, _, deadlineErr := storage.Load(sessionRuntimeUnder(deadlineContext), contractTestSessionId); false == errors.Is(deadlineErr, context.DeadlineExceeded) {
        t.Fatalf("expected a context past its deadline to answer it, got %v", deadlineErr)
    }
}

func assertStorageJudgesItsArgumentsBeforeADoneContext(t *testing.T, factory storageFactory) {
    closed := closedStorage(t, factory)

    _, _, closedLoadErr := closed.Load(sessionRuntimeUnder(cancelledContext()), "")
    requireErrorMessage(t, closedLoadErr, "session storage is closed")
    requireErrorMessage(t, closed.Save(sessionRuntimeUnder(cancelledContext()), "", map[string]any{}, bound.Duration{}), "session storage is closed")
    requireErrorMessage(t, closed.Delete(sessionRuntimeUnder(cancelledContext()), "", sessioncontract.DeleteOptions{}), "session storage is closed")

    storage := factory(t, clock.NewSystemClock())
    defer storage.CloseWithContext(context.Background())

    _, _, idLoadErr := storage.Load(sessionRuntimeUnder(cancelledContext()), "")
    requireErrorMessage(t, idLoadErr, "session id is required in load session")
    requireErrorMessage(t, storage.Save(sessionRuntimeUnder(cancelledContext()), "", map[string]any{}, bound.Duration{}), "session id is required in save session")
    requireErrorMessage(t, storage.Delete(sessionRuntimeUnder(cancelledContext()), "", sessioncontract.DeleteOptions{}), "session id is required in delete session")

    requireErrorMessage(t, storage.Save(sessionRuntimeUnder(cancelledContext()), contractTestSessionId, map[string]any{}, bound.Duration{}), "the session ttl is required")
}

func assertStorageRefusesAnAbsentTtlAndStoresNothing(t *testing.T, factory storageFactory) {
    storage := factory(t, clock.NewSystemClock())
    defer storage.CloseWithContext(context.Background())

    requireErrorMessage(t, storage.Save(sessionRuntime(), contractTestSessionId, map[string]any{"a": 1}, bound.Duration{}), "the session ttl is required")

    if _, exists, _ := storage.Load(sessionRuntime(), contractTestSessionId); true == exists {
        t.Fatalf("expected a refused ttl to store nothing")
    }
}

func assertStorageRefusesATtlBelowASecond(t *testing.T, factory storageFactory) {
    storage := factory(t, clock.NewSystemClock())
    defer storage.CloseWithContext(context.Background())

    saveErr := storage.Save(sessionRuntime(), contractTestSessionId, map[string]any{"a": 1}, bound.Of(time.Millisecond))
    if nil == saveErr || "ttl" != exception.LogContext(saveErr, exception.LogContextOptions{})["field"] {
        t.Fatalf("expected a ttl under a second to be refused naming the ttl, got %v", saveErr)
    }
}

func assertStorageKeepsAnUnlimitedTtl(t *testing.T, factory storageFactory) {
    frozenClock := clock.NewFrozenClock(time.Unix(1_000_000, 0))
    storage := factory(t, frozenClock)
    defer storage.CloseWithContext(context.Background())

    if saveErr := storage.Save(sessionRuntime(), contractTestSessionId, map[string]any{"a": 1}, bound.UnlimitedDuration()); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    frozenClock.Advance(100 * 365 * 24 * time.Hour)

    if _, exists, loadErr := storage.Load(sessionRuntime(), contractTestSessionId); false == exists || nil != loadErr {
        t.Fatalf("expected an unlimited session never to lapse, got %v and %v", exists, loadErr)
    }
}

func sessionRuntime() containercontract.Runtime {
    return sessionRuntimeUnder(context.Background())
}

func sessionRuntimeUnder(ctx context.Context) containercontract.Runtime {
    return runtime.NewRun(ctx, container.NewContainer(container.ContainerConfig{}).NewScope())
}

func defaultSessionFileModes() sessionFileModes {
    return sessionFileModes{file: DefaultFileStorageFileMode, directory: DefaultFileStorageDirectoryMode}
}

/* the umask is process-wide: no session test runs in parallel, so a test asserting a created mode sets it to zero and restores it */
func withZeroUmask(t *testing.T) {
    t.Helper()

    previousUmask := syscall.Umask(0)
    t.Cleanup(func() { syscall.Umask(previousUmask) })
}

func requirePermission(t *testing.T, path string, expected os.FileMode) {
    t.Helper()

    info, statErr := os.Stat(path)
    if nil != statErr {
        t.Fatalf("unexpected stat error on %s: %s", path, statErr.Error())
    }

    if expected != info.Mode().Perm() {
        t.Fatalf("expected %s at %#o, got %#o", path, uint32(expected), uint32(info.Mode().Perm()))
    }
}

func (instance *contextBlockingStorage) Touch(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, interval time.Duration) (bool, error) {
    return instance.inner.Touch(runtimeInstance, sessionId, ttl, interval)
}

func (instance *contextBlockingStorage) Shorten(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration) (bool, error) {
    return instance.inner.Shorten(runtimeInstance, sessionId, ttl)
}

func (instance *contextBlockingStorage) Admit(runtimeInstance containercontract.Runtime, sessionId string, account string, options sessioncontract.AdmitOptions) (sessioncontract.AdmitResult, error) {
    return instance.inner.Admit(runtimeInstance, sessionId, account, options)
}

func (instance *contextRecordingStorage) Touch(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, interval time.Duration) (bool, error) {
    return instance.inner.Touch(runtimeInstance, sessionId, ttl, interval)
}

func (instance *contextRecordingStorage) Shorten(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration) (bool, error) {
    return instance.inner.Shorten(runtimeInstance, sessionId, ttl)
}

func (instance *contextRecordingStorage) Admit(runtimeInstance containercontract.Runtime, sessionId string, account string, options sessioncontract.AdmitOptions) (sessioncontract.AdmitResult, error) {
    return instance.inner.Admit(runtimeInstance, sessionId, account, options)
}

func everyStorageFactory() map[string]storageFactory {
    factories := fileStorageFactories()
    factories["in memory"] = inMemoryStorageFactory

    return factories
}

func runEveryStorage(t *testing.T, assertion func(t *testing.T, factory storageFactory)) {
    for name, factory := range everyStorageFactory() {
        t.Run(name, func(t *testing.T) {
            assertion(t, factory)
        })
    }
}

func conformanceClock() *clock.FrozenClock {
    return clock.NewFrozenClock(time.Date(2026, time.March, 1, 12, 0, 0, 0, time.UTC))
}

func mustStore(t *testing.T, storage sessioncontract.Storage, sessionId string, ttl time.Duration) {
    t.Helper()

    if saveErr := storage.Save(sessionRuntime(), sessionId, map[string]any{"id": sessionId}, bound.Of(ttl)); nil != saveErr {
        t.Fatalf("unexpected save error for %s: %v", sessionId, saveErr)
    }
}

func mustAdmit(t *testing.T, storage sessioncontract.Storage, sessionId string, account string, limit bound.Count) []string {
    t.Helper()

    admission, admitErr := storage.Admit(sessionRuntime(), sessionId, account, sessioncontract.AdmitOptions{Limit: limit})
    if nil != admitErr {
        t.Fatalf("unexpected admit error for %s: %v", sessionId, admitErr)
    }

    if len(admission.EvictedIds) != admission.EvictedCount {
        t.Fatalf("expected a storage holding clear ids to name every entry it removed, got %d removed and %v named", admission.EvictedCount, admission.EvictedIds)
    }

    return admission.EvictedIds
}

func requireHeld(t *testing.T, storage sessioncontract.Storage, expected map[string]bool) {
    t.Helper()

    for sessionId, held := range expected {
        _, exists, loadErr := storage.Load(sessionRuntime(), sessionId)
        if nil != loadErr || held != exists {
            t.Fatalf("expected %s held %t, got %t (%v)", sessionId, held, exists, loadErr)
        }
    }
}

func TestStorage_Admit_PastTheLimitRemovesTheAccountsOldestAndAnswersThem(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        storage := factory(t, conformanceClock())
        defer storage.CloseWithContext(context.Background())

        for _, sessionId := range []string{"first", "second", "third"} {
            mustStore(t, storage, sessionId, time.Hour)
        }

        mustAdmit(t, storage, "first", "account", bound.Of(2))
        mustAdmit(t, storage, "second", "account", bound.Of(2))

        evictedIds := mustAdmit(t, storage, "third", "account", bound.Of(2))
        if 1 != len(evictedIds) || "first" != evictedIds[0] {
            t.Fatalf("expected the oldest evicted, got %v", evictedIds)
        }

        requireHeld(t, storage, map[string]bool{"first": false, "second": true, "third": true})
    })
}

func TestStorage_Admit_ForgetsLapsedAndDeletedSessionsBeforeCounting(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        frozenClock := conformanceClock()
        storage := factory(t, frozenClock)
        defer storage.CloseWithContext(context.Background())

        mustStore(t, storage, "lapsing", time.Minute)
        mustStore(t, storage, "deleted", time.Hour)
        mustStore(t, storage, "kept", time.Hour)

        for _, sessionId := range []string{"lapsing", "deleted", "kept"} {
            mustAdmit(t, storage, sessionId, "account", bound.Of(3))
        }

        if deleteErr := storage.Delete(sessionRuntime(), "deleted", sessioncontract.DeleteOptions{}); nil != deleteErr {
            t.Fatalf("unexpected delete error: %v", deleteErr)
        }

        frozenClock.Advance(2 * time.Minute)

        mustStore(t, storage, "newest", time.Hour)

        if evictedIds := mustAdmit(t, storage, "newest", "account", bound.Of(2)); 0 != len(evictedIds) {
            t.Fatalf("expected the lapsed and the deleted sessions to hold no place, got %v evicted", evictedIds)
        }

        requireHeld(t, storage, map[string]bool{"kept": true, "newest": true})
    })
}

func TestStorage_Admit_IsIdempotentForAPairAlreadyRecorded(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        storage := factory(t, conformanceClock())
        defer storage.CloseWithContext(context.Background())

        mustStore(t, storage, "first", time.Hour)
        mustStore(t, storage, "second", time.Hour)
        mustAdmit(t, storage, "first", "account", bound.Of(2))
        mustAdmit(t, storage, "second", "account", bound.Of(2))

        if evictedIds := mustAdmit(t, storage, "first", "account", bound.Of(2)); 0 != len(evictedIds) {
            t.Fatalf("expected a second admission of a recorded pair to evict nothing, got %v", evictedIds)
        }

        mustStore(t, storage, "third", time.Hour)

        if evictedIds := mustAdmit(t, storage, "third", "account", bound.Of(2)); 1 != len(evictedIds) || "first" != evictedIds[0] {
            t.Fatalf("expected the second admission to keep the first's place in the order, got %v", evictedIds)
        }
    })
}

func TestStorage_Admit_RefusesAnEmptyAccountAnUnknownIdAndAnAbsentLimit(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        storage := factory(t, conformanceClock())
        defer storage.CloseWithContext(context.Background())

        mustStore(t, storage, "stored", time.Hour)

        if _, admitErr := storage.Admit(sessionRuntime(), "stored", "", sessioncontract.AdmitOptions{Limit: bound.Of(1)}); nil == admitErr {
            t.Fatal("expected an empty account refused")
        }

        if _, admitErr := storage.Admit(sessionRuntime(), "unknown", "account", sessioncontract.AdmitOptions{Limit: bound.Of(1)}); nil == admitErr || "the session admitted is not stored" != admitErr.Error() {
            t.Fatalf("expected an unknown id refused, got %v", admitErr)
        }

        if _, admitErr := storage.Admit(sessionRuntime(), "stored", "account", sessioncontract.AdmitOptions{Limit: bound.Count{}}); nil == admitErr {
            t.Fatal("expected an absent limit refused")
        }

        if _, admitErr := storage.Admit(sessionRuntime(), "stored", "account", sessioncontract.AdmitOptions{Limit: bound.Of(0)}); nil == admitErr {
            t.Fatal("expected a limit below one refused")
        }
    })
}

func TestStorage_Admit_UnlimitedRecordsAndEvictsNothing(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        storage := factory(t, conformanceClock())
        defer storage.CloseWithContext(context.Background())

        for index := range 5 {
            sessionId := fmt.Sprintf("held-%d", index)
            mustStore(t, storage, sessionId, time.Hour)

            if evictedIds := mustAdmit(t, storage, sessionId, "account", bound.UnlimitedCount()); 0 != len(evictedIds) {
                t.Fatalf("expected no eviction under no limit, got %v", evictedIds)
            }
        }

        mustStore(t, storage, "capped", time.Hour)

        if evictedIds := mustAdmit(t, storage, "capped", "account", bound.Of(2)); 4 != len(evictedIds) {
            t.Fatalf("expected the five recorded under no limit to count, got %v evicted", evictedIds)
        }
    })
}

func TestStorage_Save_KeepsTheAccountAnEntryWasAdmittedUnder(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        storage := factory(t, conformanceClock())
        defer storage.CloseWithContext(context.Background())

        mustStore(t, storage, "first", time.Hour)
        mustAdmit(t, storage, "first", "account", bound.Of(1))
        mustStore(t, storage, "first", time.Hour)
        mustStore(t, storage, "second", time.Hour)

        if evictedIds := mustAdmit(t, storage, "second", "account", bound.Of(1)); 1 != len(evictedIds) || "first" != evictedIds[0] {
            t.Fatalf("expected the saved-again entry to keep its account, got %v evicted", evictedIds)
        }
    })
}

func sweepLapsedEntries(storage sessioncontract.Storage) {
    switch typed := storage.(type) {
    case *InMemoryStorage:
        typed.cleanupExpired()
    case *FileStorage:
        typed.mutex.Lock()
        typed.purgeExpiredLocked()
        typed.mutex.Unlock()
    }
}

func TestStorage_Save_ALapsedEntrySavedAgainIsCountedUnderTheAccountItsValuesCarry(t *testing.T) {
    for _, swept := range []bool{false, true} {
        t.Run(fmt.Sprintf("swept %t", swept), func(t *testing.T) {
            runEveryStorage(t, func(t *testing.T, factory storageFactory) {
                frozenClock := conformanceClock()
                storage := factory(t, frozenClock)
                defer storage.CloseWithContext(context.Background())

                mustStore(t, storage, "first", time.Minute)
                mustAdmit(t, storage, "first", "account", bound.Of(1))

                frozenClock.Advance(2 * time.Minute)
                if true == swept {
                    sweepLapsedEntries(storage)
                }

                if saveErr := storage.Save(sessionRuntime(), "first", map[string]any{SessionKeyAccount: "account"}, bound.Of(time.Hour)); nil != saveErr {
                    t.Fatalf("unexpected save error: %v", saveErr)
                }

                mustStore(t, storage, "second", time.Hour)

                if evictedIds := mustAdmit(t, storage, "second", "account", bound.Of(1)); 1 != len(evictedIds) || "first" != evictedIds[0] {
                    t.Fatalf("expected the entry saved again after its lapse counted under its account, got %v evicted", evictedIds)
                }
            })
        })
    }
}

func TestStorage_Save_ALapsedEntrySavedAgainIsTheNewestOfItsAccount(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        frozenClock := conformanceClock()
        storage := factory(t, frozenClock)
        defer storage.CloseWithContext(context.Background())

        mustStore(t, storage, "lapsing", time.Minute)
        mustStore(t, storage, "kept", time.Hour)
        mustAdmit(t, storage, "lapsing", "account", bound.Of(3))
        mustAdmit(t, storage, "kept", "account", bound.Of(3))

        frozenClock.Advance(2 * time.Minute)

        if saveErr := storage.Save(sessionRuntime(), "lapsing", map[string]any{SessionKeyAccount: "account"}, bound.Of(time.Hour)); nil != saveErr {
            t.Fatalf("unexpected save error: %v", saveErr)
        }

        mustStore(t, storage, "newest", time.Hour)

        if evictedIds := mustAdmit(t, storage, "newest", "account", bound.Of(2)); 1 != len(evictedIds) || "kept" != evictedIds[0] {
            t.Fatalf("expected the entry saved again after its lapse ordered after the older live one, got %v evicted", evictedIds)
        }
    })
}

func TestStorage_Save_TheSaveBeforeAnAdmissionLeavesTheEntryOutOfTheIndex(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        storage := factory(t, conformanceClock())
        defer storage.CloseWithContext(context.Background())

        if saveErr := storage.Save(sessionRuntime(), "pending", map[string]any{SessionKeyAccount: "account", SessionKeyAdmissionPending: true}, bound.Of(time.Hour)); nil != saveErr {
            t.Fatalf("unexpected save error: %v", saveErr)
        }

        mustStore(t, storage, "admitted", time.Hour)

        if evictedIds := mustAdmit(t, storage, "admitted", "account", bound.Of(1)); 0 != len(evictedIds) {
            t.Fatalf("expected an entry whose admission is pending to hold no place, got %v evicted", evictedIds)
        }

        if evictedIds := mustAdmit(t, storage, "pending", "account", bound.Of(1)); 1 != len(evictedIds) || "admitted" != evictedIds[0] {
            t.Fatalf("expected the pending entry's own admission to count it, got %v evicted", evictedIds)
        }
    })
}

func TestStorage_Admit_AnotherAccountsSessionsAreNotCounted(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        storage := factory(t, conformanceClock())
        defer storage.CloseWithContext(context.Background())

        mustStore(t, storage, "other", time.Hour)
        mustStore(t, storage, "mine", time.Hour)
        mustAdmit(t, storage, "other", "other-account", bound.Of(1))

        if evictedIds := mustAdmit(t, storage, "mine", "account", bound.Of(1)); 0 != len(evictedIds) {
            t.Fatalf("expected another account's session not counted, got %v", evictedIds)
        }
    })
}

func assertStorageTouchOnAMissingOrLapsedIdAnswersFalseAndCreatesNothing(t *testing.T, factory storageFactory) {
    frozenClock := conformanceClock()
    storage := factory(t, frozenClock)
    defer storage.CloseWithContext(context.Background())

    if touched, touchErr := storage.Touch(sessionRuntime(), "missing", bound.Of(time.Hour), time.Minute); nil != touchErr || true == touched {
        t.Fatalf("expected a missing id answered false, got %t %v", touched, touchErr)
    }

    mustStore(t, storage, "lapsing", time.Minute)
    frozenClock.Advance(time.Minute)

    if touched, touchErr := storage.Touch(sessionRuntime(), "lapsing", bound.Of(time.Hour), time.Second); nil != touchErr || true == touched {
        t.Fatalf("expected a lapsed id answered false, got %t %v", touched, touchErr)
    }

    requireHeld(t, storage, map[string]bool{"missing": false, "lapsing": false})
}

func assertStorageTouchMovesTheExpiryOnlyPastTheInterval(t *testing.T, factory storageFactory) {
    frozenClock := conformanceClock()
    storage := factory(t, frozenClock)
    defer storage.CloseWithContext(context.Background())

    mustStore(t, storage, "read", time.Hour)
    frozenClock.Advance(10 * time.Minute)

    if touched, touchErr := storage.Touch(sessionRuntime(), "read", bound.Of(time.Hour), 30*time.Minute); nil != touchErr || true == touched {
        t.Fatalf("expected no write within the interval, got %t %v", touched, touchErr)
    }

    frozenClock.Advance(25 * time.Minute)

    if touched, touchErr := storage.Touch(sessionRuntime(), "read", bound.Of(time.Hour), 30*time.Minute); nil != touchErr || false == touched {
        t.Fatalf("expected a write past the interval, got %t %v", touched, touchErr)
    }

    frozenClock.Advance(50 * time.Minute)

    requireHeld(t, storage, map[string]bool{"read": true})

    frozenClock.Advance(10 * time.Minute)

    requireHeld(t, storage, map[string]bool{"read": false})
}

func assertStorageTouchHasNothingToMoveUnderAnUnlimitedTtl(t *testing.T, factory storageFactory) {
    storage := factory(t, conformanceClock())
    defer storage.CloseWithContext(context.Background())

    mustStore(t, storage, "read", time.Hour)

    if touched, touchErr := storage.Touch(sessionRuntime(), "read", bound.UnlimitedDuration(), 0); nil != touchErr || true == touched {
        t.Fatalf("expected nothing moved under an unlimited ttl, got %t %v", touched, touchErr)
    }

    if _, touchErr := storage.Touch(sessionRuntime(), "read", bound.Of(time.Hour), -time.Second); nil == touchErr {
        t.Fatal("expected a negative interval refused")
    }
}

func TestStorage_Touch_MovesTheExpiryOnlyPastTheInterval(t *testing.T) {
    runEveryStorage(t, assertStorageTouchMovesTheExpiryOnlyPastTheInterval)
}

func TestStorage_Touch_HasNothingToMoveUnderAnUnlimitedTtl(t *testing.T) {
    runEveryStorage(t, assertStorageTouchHasNothingToMoveUnderAnUnlimitedTtl)
}

func TestStorage_Touch_AnEntryExactlyTheIntervalOldIsNotWritten(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        frozenClock := conformanceClock()
        storage := factory(t, frozenClock)
        defer storage.CloseWithContext(context.Background())

        mustStore(t, storage, "read", time.Hour)
        frozenClock.Advance(30 * time.Minute)

        if touched, touchErr := storage.Touch(sessionRuntime(), "read", bound.Of(time.Hour), 30*time.Minute); nil != touchErr || true == touched {
            t.Fatalf("expected no write at the interval itself, got %t %v", touched, touchErr)
        }

        frozenClock.Advance(time.Nanosecond)

        if touched, touchErr := storage.Touch(sessionRuntime(), "read", bound.Of(time.Hour), 30*time.Minute); nil != touchErr || false == touched {
            t.Fatalf("expected a write once past the interval, got %t %v", touched, touchErr)
        }
    })
}

func TestStorage_Shorten_BringsALaterOrUnlimitedExpiryInAndNeverLengthensOrCreates(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        frozenClock := conformanceClock()
        storage := factory(t, frozenClock)
        defer storage.CloseWithContext(context.Background())

        mustStore(t, storage, "later", 720*time.Hour)
        if saveErr := storage.Save(sessionRuntime(), "unlimited", map[string]any{"id": "unlimited"}, bound.UnlimitedDuration()); nil != saveErr {
            t.Fatalf("unexpected save error: %v", saveErr)
        }
        mustStore(t, storage, "earlier", time.Hour)
        mustStore(t, storage, "deleted", 720*time.Hour)
        if deleteErr := storage.Delete(sessionRuntime(), "deleted", sessioncontract.DeleteOptions{}); nil != deleteErr {
            t.Fatalf("unexpected delete error: %v", deleteErr)
        }

        for sessionId, expected := range map[string]bool{"later": true, "unlimited": true, "earlier": false, "deleted": false, "missing": false} {
            if shortened, shortenErr := storage.Shorten(sessionRuntime(), sessionId, bound.Of(48*time.Hour)); nil != shortenErr || expected != shortened {
                t.Fatalf("expected %s shortened %t, got %t %v", sessionId, expected, shortened, shortenErr)
            }
        }

        if shortened, shortenErr := storage.Shorten(sessionRuntime(), "later", bound.Of(48*time.Hour)); nil != shortenErr || true == shortened {
            t.Fatalf("expected a second shorten to the same end to write nothing, got %t %v", shortened, shortenErr)
        }

        if shortened, shortenErr := storage.Shorten(sessionRuntime(), "later", bound.UnlimitedDuration()); nil != shortenErr || true == shortened {
            t.Fatalf("expected nothing to shorten under an unlimited ttl, got %t %v", shortened, shortenErr)
        }

        if data, _, _ := storage.Load(sessionRuntime(), "later"); "later" != data["id"] {
            t.Fatalf("expected the values left as stored, got %v", data)
        }

        frozenClock.Advance(time.Hour + time.Second)

        requireHeld(t, storage, map[string]bool{"later": true, "unlimited": true, "earlier": false, "deleted": false, "missing": false})

        frozenClock.Advance(47 * time.Hour)

        requireHeld(t, storage, map[string]bool{"later": false, "unlimited": false})
    })
}

func TestStorage_Admit_RefusesALapsedId(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        frozenClock := conformanceClock()
        storage := factory(t, frozenClock)
        defer storage.CloseWithContext(context.Background())

        mustStore(t, storage, "lapsing", time.Minute)
        frozenClock.Advance(time.Minute)

        if _, admitErr := storage.Admit(sessionRuntime(), "lapsing", "account", sessioncontract.AdmitOptions{Limit: bound.Of(1)}); nil == admitErr || "the session admitted is not stored" != admitErr.Error() {
            t.Fatalf("expected a lapsed id refused, got %v", admitErr)
        }
    })
}

func TestStorage_Admit_ALapsedEntryNoWriteRemovedHoldsNoPlace(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        frozenClock := conformanceClock()
        storage := factory(t, frozenClock)
        defer storage.CloseWithContext(context.Background())

        mustStore(t, storage, "lapsing", time.Minute)
        mustStore(t, storage, "kept", time.Hour)
        mustStore(t, storage, "newest", time.Hour)
        mustAdmit(t, storage, "lapsing", "account", bound.Of(3))
        mustAdmit(t, storage, "kept", "account", bound.Of(3))

        frozenClock.Advance(2 * time.Minute)

        if evictedIds := mustAdmit(t, storage, "newest", "account", bound.Of(2)); 0 != len(evictedIds) {
            t.Fatalf("expected the lapsed entry to hold no place, got %v evicted", evictedIds)
        }
    })
}

func TestStorage_Admit_KeepsTheOrderOfAdmissionsUnderAClockThatDoesNotMove(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        storage := factory(t, conformanceClock())
        defer storage.CloseWithContext(context.Background())

        for _, sessionId := range []string{"c-oldest", "b-middle", "a-newest"} {
            mustStore(t, storage, sessionId, time.Hour)
        }

        mustAdmit(t, storage, "c-oldest", "account", bound.Of(2))
        mustAdmit(t, storage, "b-middle", "account", bound.Of(2))

        if evictedIds := mustAdmit(t, storage, "a-newest", "account", bound.Of(2)); 1 != len(evictedIds) || "c-oldest" != evictedIds[0] {
            t.Fatalf("expected the first admitted evicted, got %v", evictedIds)
        }
    })
}

func TestStorage_Admit_NeverEvictsTheIdBeingAdmittedPastALoweredLimit(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        storage := factory(t, conformanceClock())
        defer storage.CloseWithContext(context.Background())

        for _, sessionId := range []string{"first", "second", "third"} {
            mustStore(t, storage, sessionId, time.Hour)
            mustAdmit(t, storage, sessionId, "account", bound.Of(3))
        }

        if evictedIds := mustAdmit(t, storage, "first", "account", bound.Of(2)); 1 != len(evictedIds) || "second" != evictedIds[0] {
            t.Fatalf("expected the oldest other than the admitted id evicted, got %v", evictedIds)
        }

        requireHeld(t, storage, map[string]bool{"first": true, "second": false, "third": true})
    })
}

type journalLogRecord struct {
    level   string
    message string
    context loggingcontract.Context
}

type recordingJournalLogger struct {
    mutex   sync.Mutex
    records []journalLogRecord
}

func (instance *recordingJournalLogger) record(level string, message string, context loggingcontract.Context) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.records = append(instance.records, journalLogRecord{level: level, message: message, context: context})
}

func (instance *recordingJournalLogger) Log(level loggingcontract.Level, message string, context loggingcontract.Context) {
    instance.record(string(level), message, context)
}

func (instance *recordingJournalLogger) Debug(message string, context loggingcontract.Context) {
    instance.record("debug", message, context)
}

func (instance *recordingJournalLogger) Info(message string, context loggingcontract.Context) {
    instance.record("info", message, context)
}

func (instance *recordingJournalLogger) Warning(message string, context loggingcontract.Context) {
    instance.record("warning", message, context)
}

func (instance *recordingJournalLogger) Error(message string, context loggingcontract.Context) {
    instance.record("error", message, context)
}

func (instance *recordingJournalLogger) Emergency(message string, context loggingcontract.Context) {
    instance.record("emergency", message, context)
}

func (instance *recordingJournalLogger) Enabled(level loggingcontract.Level) bool {
    return true
}

func (instance *recordingJournalLogger) CauseChainDepth() int {
    return 8
}
