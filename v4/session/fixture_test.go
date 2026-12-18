package session

import (
    "context"
    "os"
    "path/filepath"
    "strings"
    "sync"
    "syscall"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/clock"
    clockcontract "github.com/precision-soft/melody/v4/clock/contract"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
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

func (instance *contextBlockingStorage) Load(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.LoadOptions) (sessioncontract.LoadResult, error) {
    ctx := runtimeInstance.Context()
    instance.record("Load")

    if true == instance.blockLoad {
        return sessioncontract.LoadResult{}, instance.block(ctx, "Load")
    }

    return instance.inner.Load(runtimeInstance, sessionId, options)
}

func (instance *contextBlockingStorage) Save(runtimeInstance containercontract.Runtime, sessionId string, data map[string]any, ttl bound.Duration, options sessioncontract.SaveOptions) error {
    ctx := runtimeInstance.Context()
    instance.record("Save")

    if true == instance.blockSave {
        return instance.block(ctx, "Save")
    }

    return instance.inner.Save(runtimeInstance, sessionId, data, ttl, options)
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

func (instance *contextRecordingStorage) Load(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.LoadOptions) (sessioncontract.LoadResult, error) {
    ctx := runtimeInstance.Context()
    instance.record("Load", ctx)

    return instance.inner.Load(runtimeInstance, sessionId, options)
}

func (instance *contextRecordingStorage) Save(runtimeInstance containercontract.Runtime, sessionId string, data map[string]any, ttl bound.Duration, options sessioncontract.SaveOptions) error {
    ctx := runtimeInstance.Context()
    instance.record("Save", ctx)

    return instance.inner.Save(runtimeInstance, sessionId, data, ttl, options)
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

func sessionRuntime() containercontract.Runtime {
    return sessionRuntimeUnder(context.Background())
}

func sessionRuntimeUnder(ctx context.Context) containercontract.Runtime {
    return runtime.NewRun(ctx, container.NewContainer(container.ContainerConfig{}).NewScope())
}

func defaultSessionFileModes() sessionFileModes {
    return sessionFileModes{file: DefaultFileStorageFileMode, directory: DefaultFileStorageDirectoryMode}
}

/* the umask is process-wide, so no session test runs in parallel */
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

func (instance *contextBlockingStorage) Touch(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.TouchOptions) (bool, error) {
    return instance.inner.Touch(runtimeInstance, sessionId, ttl, options)
}

func (instance *contextBlockingStorage) Shorten(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.ShortenOptions) (bool, error) {
    return instance.inner.Shorten(runtimeInstance, sessionId, ttl, options)
}

func (instance *contextBlockingStorage) Admit(runtimeInstance containercontract.Runtime, sessionId string, account string, options sessioncontract.AdmitOptions) (sessioncontract.AdmitResult, error) {
    return instance.inner.Admit(runtimeInstance, sessionId, account, options)
}

func (instance *contextRecordingStorage) Touch(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.TouchOptions) (bool, error) {
    return instance.inner.Touch(runtimeInstance, sessionId, ttl, options)
}

func (instance *contextRecordingStorage) Shorten(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.ShortenOptions) (bool, error) {
    return instance.inner.Shorten(runtimeInstance, sessionId, ttl, options)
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

    if saveErr := storage.Save(sessionRuntime(), sessionId, map[string]any{"id": sessionId}, bound.Of(ttl), sessioncontract.SaveOptions{}); nil != saveErr {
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
        loadResult, loadErr := storage.Load(sessionRuntime(), sessionId, sessioncontract.LoadOptions{})
        exists := loadResult.Found
        if nil != loadErr || held != exists {
            t.Fatalf("expected %s held %t, got %t (%v)", sessionId, held, exists, loadErr)
        }
    }
}

func SweepLapsedEntries(storage sessioncontract.Storage) {
    switch typed := storage.(type) {
    case *InMemoryStorage:
        typed.cleanupExpired()
    case *FileStorage:
        typed.mutex.Lock()
        typed.purgeExpiredLocked()
        typed.mutex.Unlock()
    }
}

func TestStorage_Touch_AnEntryExactlyTheIntervalOldIsNotWritten(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        frozenClock := conformanceClock()
        storage := factory(t, frozenClock)
        defer storage.CloseWithContext(context.Background())

        mustStore(t, storage, "read", time.Hour)
        frozenClock.Advance(30 * time.Minute)

        if touched, touchErr := storage.Touch(sessionRuntime(), "read", bound.Of(time.Hour), sessioncontract.TouchOptions{Interval: bound.Of(30 * time.Minute)}); nil != touchErr || true == touched {
            t.Fatalf("expected no write at the interval itself, got %t %v", touched, touchErr)
        }

        frozenClock.Advance(time.Nanosecond)

        if touched, touchErr := storage.Touch(sessionRuntime(), "read", bound.Of(time.Hour), sessioncontract.TouchOptions{Interval: bound.Of(30 * time.Minute)}); nil != touchErr || false == touched {
            t.Fatalf("expected a write once past the interval, got %t %v", touched, touchErr)
        }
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

func abandonFileStorage(storage *FileStorage) {
    releaseSessionFileStorageLock(storage.lockFile)
    storage.lockFile = nil
}

func journalRecordCount(t *testing.T, path string) int {
    t.Helper()

    return strings.Count(mustReadJournal(t, path), "\n") - 1
}

func journalSize(t *testing.T, path string) int64 {
    t.Helper()

    stat, statErr := os.Stat(sessionJournalPath(path))
    if nil != statErr {
        t.Fatalf("unexpected journal stat error: %v", statErr)
    }

    return stat.Size()
}

func mustSave(t *testing.T, storage *FileStorage, sessionId string, data map[string]any) {
    t.Helper()

    if saveErr := storage.Save(sessionRuntime(), sessionId, data, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("unexpected save error for %s: %v", sessionId, saveErr)
    }
}

func newJournalStorage(t *testing.T, path string, config FileStorageConfig) *FileStorage {
    t.Helper()

    storage, storageErr := NewFileStorage(path, config)
    if nil != storageErr {
        t.Fatalf("unexpected storage error: %v", storageErr)
    }

    return storage
}

func openSeededSessionFile(t *testing.T, flag int) *os.File {
    t.Helper()

    path := filepath.Join(t.TempDir(), "session.json")

    if writeErr := os.WriteFile(path, []byte("{}"), 0644); nil != writeErr {
        t.Fatalf("unexpected error seeding the storage file: %s", writeErr.Error())
    }

    fileInstance, openErr := os.OpenFile(path, flag, 0644)
    if nil != openErr {
        t.Fatalf("unexpected open error: %s", openErr.Error())
    }

    t.Cleanup(func() {
        _ = fileInstance.Close()
    })

    return fileInstance
}
