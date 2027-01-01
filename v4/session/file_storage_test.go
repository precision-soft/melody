package session

import (
    "bytes"
    "context"
    "encoding/json"
    "errors"
    "fmt"
    "math"
    "os"
    "path/filepath"
    "reflect"
    "strconv"
    "strings"
    "sync"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/clock"
    clockcontract "github.com/precision-soft/melody/v4/clock/contract"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/internal/legacyv3"
    serializercontract "github.com/precision-soft/melody/v4/serializer/contract"
    sessioncontract "github.com/precision-soft/melody/v4/session/contract"
)

func TestFileStorage_Close_DoesNotCloseInjectedFile(t *testing.T) {
    fileInstance, err := os.CreateTemp("", "melody_session_injected_*.json")
    if nil != err {
        t.Fatalf("unexpected create temp error: %s", err.Error())
    }

    defer func() {
        _ = fileInstance.Close()
        _ = os.Remove(fileInstance.Name())
    }()

    storage, err := NewFileStorageOverFile(fileInstance, FileStorageConfig{})
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }

    closeErr := storage.CloseWithContext(t.Context())
    if nil != closeErr {
        t.Fatalf("unexpected close error: %s", closeErr.Error())
    }

    _, writeErr := fileInstance.WriteString("x")
    if nil != writeErr {
        t.Fatalf("expected injected file to remain open, got write error: %s", writeErr.Error())
    }
}

func TestFileStorage_Close_ClosesOwnedFile(t *testing.T) {
    fileInstance, err := os.CreateTemp("", "melody_session_owned_*.json")
    if nil != err {
        t.Fatalf("unexpected create temp error: %s", err.Error())
    }

    path := fileInstance.Name()

    _ = fileInstance.Close()
    _ = os.Remove(path)

    /* the session outlives the test however slow the disk is */
    frozenClock := clock.NewFrozenClock(time.Now())

    storage, err := NewFileStorage(path, FileStorageConfig{Clock: frozenClock})
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }

    saveErr := storage.Save(
        sessionRuntime(),
        "abc",
        map[string]any{"k": "v"},
        bound.Of(2*time.Second),
        sessioncontract.SaveOptions{},
    )
    if nil != saveErr {
        t.Fatalf("unexpected save error: %s", saveErr.Error())
    }

    closeErr := storage.CloseWithContext(t.Context())
    if nil != closeErr {
        t.Fatalf("unexpected close error: %s", closeErr.Error())
    }

    /* what the storage owned is released: a storage that refuses a held lock at once opens the path and reads the session */
    reopened, reopenErr := NewFileStorage(path, FileStorageConfig{Clock: frozenClock, LockWaitTimeout: bound.Of(time.Duration(0))})
    if nil != reopenErr {
        t.Fatalf("expected the path released by the close, got %v", reopenErr)
    }

    if loadResult, loadErr := reopened.Load(sessionRuntime(), "abc", sessioncontract.LoadOptions{}); nil != loadErr || false == loadResult.Found {
        t.Fatalf("expected the session persisted before the close, got %t %v", loadResult.Found, loadErr)
    }

    _ = reopened.CloseWithContext(t.Context())

    _ = os.Remove(path)
}

func TestFileStorage_Save_PersistsAcrossInstances_ByPath(t *testing.T) {
    fileInstance, err := os.CreateTemp("", "melody_session_persist_path_*.json")
    if nil != err {
        t.Fatalf("unexpected create temp error: %s", err.Error())
    }

    path := fileInstance.Name()

    _ = fileInstance.Close()
    _ = os.Remove(path)

    storage1, err := NewFileStorage(path, FileStorageConfig{})
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }

    saveErr := storage1.Save(
        sessionRuntime(),
        "abc",
        map[string]any{"k": "v"},
        bound.UnlimitedDuration(),
        sessioncontract.SaveOptions{},
    )
    if nil != saveErr {
        t.Fatalf("unexpected save error: %s", saveErr.Error())
    }

    loadResult, loadAfterSaveErr := storage1.Load(sessionRuntime(), "abc", sessioncontract.LoadOptions{})
    loadAfterSaveExists := loadResult.Found
    loadAfterSaveData := loadResult.Values
    if nil != loadAfterSaveErr {
        t.Fatalf("unexpected load error: %s", loadAfterSaveErr.Error())
    }

    if false == loadAfterSaveExists {
        t.Fatalf("expected session to exist after save")
    }

    if "v" != loadAfterSaveData["k"].(string) {
        t.Fatalf("expected saved value")
    }

    closeErr := storage1.CloseWithContext(t.Context())
    if nil != closeErr {
        t.Fatalf("unexpected close error: %s", closeErr.Error())
    }

    storage2, err := NewFileStorage(path, FileStorageConfig{})
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }

    loadResult, loadErr := storage2.Load(sessionRuntime(), "abc", sessioncontract.LoadOptions{})
    exists := loadResult.Found
    data := loadResult.Values
    if nil != loadErr {
        t.Fatalf("unexpected load error: %s", loadErr.Error())
    }

    if false == exists {
        t.Fatalf("expected session to exist after reload")
    }

    if "v" != data["k"].(string) {
        t.Fatalf("expected persisted value")
    }

    _ = storage2.CloseWithContext(t.Context())
    _ = os.Remove(path)
}

func TestFileStorage_Save_PersistsAcrossInstances_ByInjectedFile(t *testing.T) {
    fileInstance, err := os.CreateTemp("", "melody_session_persist_injected_*.json")
    if nil != err {
        t.Fatalf("unexpected create temp error: %s", err.Error())
    }

    defer func() {
        _ = fileInstance.Close()
        _ = os.Remove(fileInstance.Name())
    }()

    storage1, err := NewFileStorageOverFile(fileInstance, FileStorageConfig{})
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }

    saveErr := storage1.Save(
        sessionRuntime(),
        "abc",
        map[string]any{"k": "v"},
        bound.UnlimitedDuration(),
        sessioncontract.SaveOptions{},
    )
    if nil != saveErr {
        t.Fatalf("unexpected save error: %s", saveErr.Error())
    }

    storage2, err := NewFileStorageOverFile(fileInstance, FileStorageConfig{})
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }

    loadResult, loadErr := storage2.Load(sessionRuntime(), "abc", sessioncontract.LoadOptions{})
    exists := loadResult.Found
    data := loadResult.Values
    if nil != loadErr {
        t.Fatalf("unexpected load error: %s", loadErr.Error())
    }

    if false == exists {
        t.Fatalf("expected session to exist after reload")
    }

    if "v" != data["k"].(string) {
        t.Fatalf("expected persisted value")
    }
}

func expireStoredEntry(t *testing.T, storage *FileStorage, sessionId string) {
    t.Helper()

    storage.mutex.Lock()
    defer storage.mutex.Unlock()

    entry, exists := storage.sessionById[sessionId]
    if false == exists {
        t.Fatalf("expected %q to be stored before its expiry is rewound", sessionId)
    }

    entry.ExpiresAt = time.Now().Add(-time.Hour).UnixNano()
    storage.sessionById[sessionId] = entry
}

func TestFileStorage_Load_ExpiredEntryIsDeleted(t *testing.T) {
    directory := t.TempDir()
    path := filepath.Join(directory, "session.json")

    storage, err := NewFileStorage(path, FileStorageConfig{JournalDisabled: true})
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }
    defer storage.CloseWithContext(context.Background())

    if saveErr := storage.Save(sessionRuntime(), "expired", map[string]any{"k": "v"}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("unexpected save error: %s", saveErr.Error())
    }

    if saveErr := storage.Save(sessionRuntime(), "live", map[string]any{"k": "live"}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("unexpected save error: %s", saveErr.Error())
    }

    expireStoredEntry(t, storage, "expired")

    loadResult, loadErr := storage.Load(sessionRuntime(), "expired", sessioncontract.LoadOptions{})
    exists := loadResult.Found
    data := loadResult.Values
    if nil != loadErr {
        t.Fatalf("unexpected load error: %s", loadErr.Error())
    }

    if true == exists {
        t.Fatalf("expected expired entry to be reported as absent, got data=%v", data)
    }

    if nil != data {
        t.Fatalf("expected nil data for expired entry, got %v", data)
    }

    if _, stillStored := storage.sessionById["expired"]; true == stillStored {
        t.Fatalf("expected the expired entry to be dropped from the in-memory state")
    }

    loadResult, liveErr := storage.Load(sessionRuntime(), "live", sessioncontract.LoadOptions{})
    liveExists := loadResult.Found
    liveData := loadResult.Values
    if nil != liveErr {
        t.Fatalf("unexpected live load error: %s", liveErr.Error())
    }
    if false == liveExists || "live" != liveData["k"] {
        t.Fatalf("expected the unexpired sibling to survive, got exists=%v data=%v", liveExists, liveData)
    }

    abandonFileStorage(storage)
    storage2, err := NewFileStorage(path, FileStorageConfig{JournalDisabled: true})
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }
    defer storage2.CloseWithContext(context.Background())

    loadResult, loadAfterReloadErr := storage2.Load(sessionRuntime(), "expired", sessioncontract.LoadOptions{})
    existsAfterReload := loadResult.Found
    if nil != loadAfterReloadErr {
        t.Fatalf("unexpected reload error: %s", loadAfterReloadErr.Error())
    }

    if true == existsAfterReload {
        t.Fatalf("expected expired entry to be persisted as removed")
    }

    loadResult, liveReloadErr := storage2.Load(sessionRuntime(), "live", sessioncontract.LoadOptions{})
    liveExistsAfterReload := loadResult.Found
    if nil != liveReloadErr {
        t.Fatalf("unexpected live reload error: %s", liveReloadErr.Error())
    }

    if false == liveExistsAfterReload {
        t.Fatalf("expected the unexpired sibling to survive the rewrite")
    }
}

func TestFileStorage_Save_PurgesEntriesThatLapsedWithoutBeingLoaded(t *testing.T) {
    directory := t.TempDir()
    path := filepath.Join(directory, "session.json")

    storage, err := NewFileStorage(path, FileStorageConfig{JournalDisabled: true})
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }
    defer storage.CloseWithContext(context.Background())

    if saveErr := storage.Save(sessionRuntime(), "lapsed", map[string]any{"k": "v"}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("unexpected save error: %s", saveErr.Error())
    }

    if saveErr := storage.Save(sessionRuntime(), "keeper", map[string]any{"k": "keeper"}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("unexpected save error: %s", saveErr.Error())
    }

    expireStoredEntry(t, storage, "lapsed")

    if saveErr := storage.Save(sessionRuntime(), "keeper", map[string]any{"k": "keeper"}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("unexpected save error: %s", saveErr.Error())
    }

    if _, stillStored := storage.sessionById["lapsed"]; true == stillStored {
        t.Fatalf("expected the lapsed entry to be purged from the in-memory state")
    }

    abandonFileStorage(storage)
    reader, err := NewFileStorage(path, FileStorageConfig{JournalDisabled: true})
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }
    defer reader.CloseWithContext(context.Background())

    if _, stillPersisted := reader.sessionById["lapsed"]; true == stillPersisted {
        t.Fatalf("expected the lapsed entry to be purged from the snapshot")
    }

    if _, keeperPersisted := reader.sessionById["keeper"]; false == keeperPersisted {
        t.Fatalf("expected the unexpired entry to survive the purge")
    }
}

func TestFileStorage_Delete_RefusesAnEmptySessionId(t *testing.T) {
    directory := t.TempDir()
    path := filepath.Join(directory, "session.json")

    storage, err := NewFileStorage(path, FileStorageConfig{})
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }
    defer storage.CloseWithContext(context.Background())

    deleteErr := storage.Delete(sessionRuntime(), "", sessioncontract.DeleteOptions{})
    if nil == deleteErr {
        t.Fatalf("expected an empty session id to be refused")
    }

    if "session id is required in delete session" != deleteErr.Error() {
        t.Fatalf("expected the empty id refusal, got %q", deleteErr.Error())
    }
}

func TestFileStorage_Delete_AfterCloseReturnsError(t *testing.T) {
    directory := t.TempDir()
    path := filepath.Join(directory, "session.json")

    storage, err := NewFileStorage(path, FileStorageConfig{})
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }

    if saveErr := storage.Save(sessionRuntime(), "abc", map[string]any{"k": "v"}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("unexpected save error: %s", saveErr.Error())
    }

    _ = storage.CloseWithContext(t.Context())

    deleteErr := storage.Delete(sessionRuntime(), "abc", sessioncontract.DeleteOptions{})
    if nil == deleteErr {
        t.Fatalf("expected delete after close to error")
    }

    if "session storage is closed" != deleteErr.Error() {
        t.Fatalf("expected the closed refusal, got %q", deleteErr.Error())
    }
}

func TestFileStorage_Delete_RemovesTheEntryAndSkipsTheFlushForAnAbsentId(t *testing.T) {
    directory := t.TempDir()
    path := filepath.Join(directory, "session.json")

    storage, err := NewFileStorage(path, FileStorageConfig{})
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }

    if saveErr := storage.Save(sessionRuntime(), "deleted", map[string]any{"k": "v"}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("unexpected save error: %s", saveErr.Error())
    }

    if saveErr := storage.Save(sessionRuntime(), "kept", map[string]any{"k": "kept"}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("unexpected save error: %s", saveErr.Error())
    }

    if deleteErr := storage.Delete(sessionRuntime(), "deleted", sessioncontract.DeleteOptions{}); nil != deleteErr {
        t.Fatalf("unexpected delete error: %s", deleteErr.Error())
    }

    if _, stillStored := storage.sessionById["deleted"]; true == stillStored {
        t.Fatalf("expected the deleted entry to be gone from the in-memory state")
    }

    loadResult, loadErr := storage.Load(sessionRuntime(), "deleted", sessioncontract.LoadOptions{})
    exists := loadResult.Found
    if nil != loadErr {
        t.Fatalf("unexpected load error: %s", loadErr.Error())
    }
    if true == exists {
        t.Fatalf("expected the deleted session to be absent")
    }

    _ = storage.CloseWithContext(t.Context())

    reader, err := NewFileStorage(path, FileStorageConfig{})
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }
    defer reader.CloseWithContext(context.Background())

    if _, stillPersisted := reader.sessionById["deleted"]; true == stillPersisted {
        t.Fatalf("expected the deleted entry to be gone from the snapshot")
    }
    if _, keptPersisted := reader.sessionById["kept"]; false == keptPersisted {
        t.Fatalf("expected the untouched entry to survive the delete")
    }

    readOnlyPath := filepath.Join(directory, "read_only.json")
    if writeErr := os.WriteFile(readOnlyPath, []byte("{}\n"), 0644); nil != writeErr {
        t.Fatalf("unexpected error seeding the read-only storage file: %s", writeErr.Error())
    }

    unwritableStorage := newFileStorageOverAReadOnlyHandle(t, readOnlyPath)

    if deleteErr := unwritableStorage.Delete(sessionRuntime(), "never-stored", sessioncontract.DeleteOptions{}); nil != deleteErr {
        t.Fatalf("expected deleting an absent id to answer success without flushing, got %s", deleteErr.Error())
    }
}

func TestFileStorage_Delete_RestoresTheEntryWhenTheFlushFails(t *testing.T) {
    fileInstance, err := os.CreateTemp("", "melody_session_delete_rollback_*.json")
    if nil != err {
        t.Fatalf("unexpected create temp error: %s", err.Error())
    }

    path := fileInstance.Name()

    defer func() {
        _ = fileInstance.Close()
        _ = os.Remove(path)
    }()

    storage, err := NewFileStorageOverFile(fileInstance, FileStorageConfig{})
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }

    if saveErr := storage.Save(sessionRuntime(), "doomed", map[string]any{"k": "v"}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("unexpected save error: %s", saveErr.Error())
    }

    if closeErr := fileInstance.Close(); nil != closeErr {
        t.Fatalf("unexpected error closing the handle: %s", closeErr.Error())
    }

    deleteErr := storage.Delete(sessionRuntime(), "doomed", sessioncontract.DeleteOptions{})
    if nil == deleteErr {
        t.Fatalf("expected the delete to fail when its flush cannot write")
    }

    if _, restored := storage.sessionById["doomed"]; false == restored {
        t.Fatalf("expected the entry to be restored after a failed flush, since the file still carries it")
    }
}

func TestFileStorage_Close_IsIdempotent(t *testing.T) {
    directory := t.TempDir()
    path := filepath.Join(directory, "session.json")

    storage, err := NewFileStorage(path, FileStorageConfig{})
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }

    if err := storage.CloseWithContext(t.Context()); nil != err {
        t.Fatalf("unexpected first close error: %s", err.Error())
    }

    if err := storage.CloseWithContext(t.Context()); nil != err {
        t.Fatalf("unexpected second close error: %s", err.Error())
    }
}

func TestNewFileStorage_RefusesAPathWhoseDirectoryCannotBeCreated(t *testing.T) {
    directory := t.TempDir()

    blockingFilePath := filepath.Join(directory, "blocking")
    if writeErr := os.WriteFile(blockingFilePath, []byte("x"), 0644); nil != writeErr {
        t.Fatalf("unexpected error seeding the blocking file: %s", writeErr.Error())
    }

    storage, storageErr := NewFileStorage(filepath.Join(blockingFilePath, "nested", "session.json"), FileStorageConfig{})
    if nil == storageErr {
        t.Fatalf("expected a path under a regular file to be refused")
    }

    if nil != storage {
        t.Fatalf("expected no storage for a path whose directory cannot be created")
    }

    if "failed to create session storage directory" != storageErr.Error() {
        t.Fatalf("expected the directory refusal, got %q", storageErr.Error())
    }
}

func TestFileStorage_Load_AfterCloseReturnsError(t *testing.T) {
    directory := t.TempDir()
    path := filepath.Join(directory, "session.json")

    storage, err := NewFileStorage(path, FileStorageConfig{})
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }

    if saveErr := storage.Save(sessionRuntime(), "abc", map[string]any{"k": "v"}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("unexpected save error: %s", saveErr.Error())
    }

    _ = storage.CloseWithContext(t.Context())

    loadResult, loadErr := storage.Load(sessionRuntime(), "abc", sessioncontract.LoadOptions{})
    exists := loadResult.Found
    if nil == loadErr {
        t.Fatalf("expected load after close to error")
    }

    if true == exists {
        t.Fatalf("expected a closed storage to answer no session")
    }

    if "session storage is closed" != loadErr.Error() {
        t.Fatalf("expected the closed refusal, got %q", loadErr.Error())
    }
}

func TestReadSessionFileAtPath_ReportsAnOpenFailureThatIsNotAMissingFile(t *testing.T) {
    directory := t.TempDir()

    blockingFilePath := filepath.Join(directory, "blocking")
    if writeErr := os.WriteFile(blockingFilePath, []byte("x"), 0644); nil != writeErr {
        t.Fatalf("unexpected error seeding the blocking file: %s", writeErr.Error())
    }

    decoded, _, readErr := readSessionFileAtPath(filepath.Join(blockingFilePath, "session.json"), sessionSnapshotFormat{})
    if nil == readErr {
        t.Fatalf("expected a path under a regular file to be reported")
    }

    if nil != decoded {
        t.Fatalf("expected no decoded snapshot on an open failure")
    }

    if "failed to open session storage file" != readErr.Error() {
        t.Fatalf("expected the open refusal, got %q", readErr.Error())
    }

    empty, _, missingErr := readSessionFileAtPath(filepath.Join(directory, "never-written.json"), sessionSnapshotFormat{})
    if nil != missingErr {
        t.Fatalf("expected a missing file to answer an empty store, got %s", missingErr.Error())
    }
    if 0 != len(empty) {
        t.Fatalf("expected an empty store for a missing file, got %d entries", len(empty))
    }
}

func TestFileStorage_FlushLocked_RefusesWhenTheInjectedHandleIsGone(t *testing.T) {
    fileInstance, err := os.CreateTemp("", "melody_session_handle_gone_*.json")
    if nil != err {
        t.Fatalf("unexpected create temp error: %s", err.Error())
    }

    defer func() {
        _ = fileInstance.Close()
        _ = os.Remove(fileInstance.Name())
    }()

    storage, err := NewFileStorageOverFile(fileInstance, FileStorageConfig{})
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }

    storage.file = nil

    saveErr := storage.Save(sessionRuntime(), "abc", map[string]any{"k": "v"}, bound.Of(time.Hour), sessioncontract.SaveOptions{})
    if nil == saveErr {
        t.Fatalf("expected the flush to refuse when there is no handle to write through")
    }

    if "session storage file is nil" != saveErr.Error() {
        t.Fatalf("expected the missing handle refusal, got %q", saveErr.Error())
    }
}

func TestFileStorage_Close_ReportsAFailingCloseOfTheOwnedFile(t *testing.T) {
    directory := t.TempDir()
    path := filepath.Join(directory, "session.json")

    storage, err := NewFileStorage(path, FileStorageConfig{})
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }

    ownedFile, createErr := os.Create(filepath.Join(directory, "owned.json"))
    if nil != createErr {
        t.Fatalf("unexpected create error: %s", createErr.Error())
    }

    if closeErr := ownedFile.Close(); nil != closeErr {
        t.Fatalf("unexpected error closing the handle: %s", closeErr.Error())
    }

    storage.file = ownedFile

    closeErr := storage.CloseWithContext(t.Context())
    if nil == closeErr {
        t.Fatalf("expected the failing close of the owned file to be reported")
    }

    if "failed to close session storage file" != closeErr.Error() {
        t.Fatalf("expected the close refusal, got %q", closeErr.Error())
    }
}

func TestFileStorage_Save_AfterCloseReturnsError(t *testing.T) {
    directory := t.TempDir()
    path := filepath.Join(directory, "session.json")

    storage, err := NewFileStorage(path, FileStorageConfig{})
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }

    _ = storage.CloseWithContext(t.Context())

    saveErr := storage.Save(sessionRuntime(), "k", map[string]any{"v": 1}, bound.Of(time.Minute), sessioncontract.SaveOptions{})
    if nil == saveErr {
        t.Fatalf("expected save after close to error")
    }
}

func TestFileStorage_AtomicWrite_DoesNotLeaveTempFiles(t *testing.T) {
    directory := t.TempDir()
    path := filepath.Join(directory, "session.json")

    storage, err := NewFileStorage(path, FileStorageConfig{})
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }
    defer storage.CloseWithContext(context.Background())

    for iteration := 0; iteration < 5; iteration++ {
        saveErr := storage.Save(
            sessionRuntime(),
            "s"+strconv.Itoa(iteration),
            map[string]any{"iteration": iteration},
            bound.Of(time.Minute),
            sessioncontract.SaveOptions{},
        )
        if nil != saveErr {
            t.Fatalf("unexpected save error: %s", saveErr.Error())
        }
    }

    entries, err := os.ReadDir(directory)
    if nil != err {
        t.Fatalf("unexpected readdir error: %s", err.Error())
    }

    for _, entry := range entries {
        name := entry.Name()
        if "session.json" == name || "session.json.journal" == name || "session.json.lock" == name {
            continue
        }

        t.Fatalf("unexpected leftover file in session directory: %s", name)
    }
}

func TestWriteSessionFileAtomically_RemovesTheTempFileWhenTheReplaceFails(t *testing.T) {
    directory := t.TempDir()
    path := filepath.Join(directory, "session.json")

    if mkdirErr := os.MkdirAll(filepath.Join(path, "occupant"), 0755); nil != mkdirErr {
        t.Fatalf("unexpected error seeding the destination: %s", mkdirErr.Error())
    }

    writeErr := writeSessionFileAtomically(path, map[string]fileSessionEntry{
        "abc": {Data: map[string]any{"k": "v"}, ExpiresAt: 0},
    }, defaultSessionFileModes())
    if nil == writeErr {
        t.Fatalf("expected the replace to fail when the destination cannot be replaced")
    }

    if "failed to replace session storage file" != writeErr.Error() {
        t.Fatalf("expected the replace refusal, got %q", writeErr.Error())
    }

    entries, readErr := os.ReadDir(directory)
    if nil != readErr {
        t.Fatalf("unexpected readdir error: %s", readErr.Error())
    }

    for _, entry := range entries {
        if "session.json" == entry.Name() {
            continue
        }

        t.Fatalf("a failed write left %s behind, so every failed write leaks a full copy of the sessions", entry.Name())
    }
}

func TestWriteSessionFileAtomically_RefusesWhenTheDirectoryCannotBeCreated(t *testing.T) {
    directory := t.TempDir()

    blockingFilePath := filepath.Join(directory, "blocking")
    if writeErr := os.WriteFile(blockingFilePath, []byte("x"), 0644); nil != writeErr {
        t.Fatalf("unexpected error seeding the blocking file: %s", writeErr.Error())
    }

    writeErr := writeSessionFileAtomically(filepath.Join(blockingFilePath, "nested", "session.json"), map[string]fileSessionEntry{}, defaultSessionFileModes())
    if nil == writeErr {
        t.Fatalf("expected a directory under a regular file to be refused")
    }

    if "failed to create session storage directory" != writeErr.Error() {
        t.Fatalf("expected the directory refusal, got %q", writeErr.Error())
    }
}

func TestNewFileStorage_RefusesAHandleThatCannotBeSeeked(t *testing.T) {
    fileInstance, err := os.CreateTemp("", "melody_session_unseekable_*.json")
    if nil != err {
        t.Fatalf("unexpected create temp error: %s", err.Error())
    }

    path := fileInstance.Name()

    defer func() {
        _ = os.Remove(path)
    }()

    if closeErr := fileInstance.Close(); nil != closeErr {
        t.Fatalf("unexpected close error: %s", closeErr.Error())
    }

    storage, storageErr := NewFileStorageOverFile(fileInstance, FileStorageConfig{})
    if nil == storageErr {
        t.Fatalf("expected a closed handle to be refused")
    }

    if nil != storage {
        t.Fatalf("expected no storage over a handle that cannot be read")
    }

    if "failed to seek session storage file" != storageErr.Error() {
        t.Fatalf("expected the seek refusal, got %q", storageErr.Error())
    }
}

func TestNewFileStorage_RefusesAHandleOpenedForAppending(t *testing.T) {
    directory := t.TempDir()
    path := filepath.Join(directory, "session.json")

    if writeErr := os.WriteFile(path, []byte("{}"), 0644); nil != writeErr {
        t.Fatalf("unexpected error seeding the storage file: %s", writeErr.Error())
    }

    fileInstance, openErr := os.OpenFile(path, os.O_RDWR|os.O_APPEND, 0644)
    if nil != openErr {
        t.Fatalf("unexpected open error: %s", openErr.Error())
    }

    defer func() {
        _ = fileInstance.Close()
    }()

    storage, storageErr := NewFileStorageOverFile(fileInstance, FileStorageConfig{})
    if nil == storageErr {
        t.Fatalf("expected an appending handle to be refused")
    }

    if nil != storage {
        t.Fatalf("expected no storage over an appending handle")
    }

    if "session storage file is opened for appending" != storageErr.Error() {
        t.Fatalf("expected the append refusal, got %q", storageErr.Error())
    }
}

func TestFileStorage_InPlaceWrite_RefusesToLandAnywhereButTheStartOfTheFile(t *testing.T) {
    directory := t.TempDir()
    path := filepath.Join(directory, "session.json")

    if writeErr := os.WriteFile(path, []byte("{}"), 0644); nil != writeErr {
        t.Fatalf("unexpected error seeding the storage file: %s", writeErr.Error())
    }

    fileInstance, openErr := os.OpenFile(path, os.O_RDWR|os.O_APPEND, 0644)
    if nil != openErr {
        t.Fatalf("unexpected open error: %s", openErr.Error())
    }

    defer func() {
        _ = fileInstance.Close()
    }()

    writeErr := writeSessionFileInPlace(
        fileInstance,
        map[string]fileSessionEntry{
            "session-1": {
                Data:      map[string]any{"userId": 1},
                ExpiresAt: 0,
            },
        },
    )
    if nil == writeErr {
        t.Fatalf("expected the in-place write to refuse an appending handle")
    }

    if "failed to write session storage file" != writeErr.Error() {
        t.Fatalf("expected the write refusal, got %q", writeErr.Error())
    }

    content, readErr := os.ReadFile(path)
    if nil != readErr {
        t.Fatalf("unexpected read error: %s", readErr.Error())
    }

    if "{}" != string(content) {
        t.Fatalf("expected the refused write to leave the document untouched, got %q", string(content))
    }
}

func TestNewFileStorage_RefusesAFileThatIsNotASnapshot(t *testing.T) {
    directory := t.TempDir()
    path := filepath.Join(directory, "session.json")

    if writeErr := os.WriteFile(path, []byte("not json at all"), 0644); nil != writeErr {
        t.Fatalf("unexpected error seeding the storage file: %s", writeErr.Error())
    }

    storage, storageErr := NewFileStorage(path, FileStorageConfig{})
    if nil == storageErr {
        t.Fatalf("expected an undecodable snapshot to be refused")
    }

    if nil != storage {
        t.Fatalf("expected no storage over an undecodable snapshot")
    }

    if "failed to decode session storage file" != storageErr.Error() {
        t.Fatalf("expected the decode refusal, got %q", storageErr.Error())
    }
}

func TestNewFileStorage_RefusesAPathThatNamesNoFile(t *testing.T) {
    for _, path := range []string{".", "./"} {
        storage, storageErr := NewFileStorage(path, FileStorageConfig{})
        if nil == storageErr {
            t.Fatalf("expected path %q to be refused", path)
        }

        if nil != storage {
            t.Fatalf("expected no storage for path %q", path)
        }

        if "invalid session storage path" != storageErr.Error() {
            t.Fatalf("expected the path refusal for %q, got %q", path, storageErr.Error())
        }
    }
}

func TestNewFileStorage_ANilClockIsTheSystemClockAndAnInjectedOneIsKeptOnBothBranches(t *testing.T) {
    frozenClock := clock.NewFrozenClock(time.Date(2026, time.August, 26, 12, 0, 0, 0, time.UTC))

    for _, injected := range []bool{false, true} {
        config := FileStorageConfig{}
        if true == injected {
            config.Clock = frozenClock
        }

        doors := []func() (*FileStorage, error){
            func() (*FileStorage, error) {
                return NewFileStorage(filepath.Join(t.TempDir(), "session.json"), config)
            },
            func() (*FileStorage, error) {
                return NewFileStorageOverFile(openSeededSessionFile(t, os.O_RDWR), config)
            },
        }

        for _, door := range doors {
            storage, storageErr := door()
            if nil != storageErr {
                t.Fatalf("unexpected storage error: %v", storageErr)
            }

            if true == injected && frozenClock != storage.clock {
                t.Fatalf("expected the injected clock to be kept, got %T", storage.clock)
            }

            if _, isSystemClock := storage.clock.(*clock.SystemClock); false == injected && false == isSystemClock {
                t.Fatalf("expected a nil clock to be the system clock, got %T", storage.clock)
            }

            _ = storage.CloseWithContext(t.Context())
        }
    }
}

func TestNewFileStorage_RefusesAnEmptyPathOrANilFileNamingTheArgument(t *testing.T) {
    cases := []struct {
        name     string
        door     func() (*FileStorage, error)
        message  string
        argument string
    }{
        {"an empty path", func() (*FileStorage, error) { return NewFileStorage("", FileStorageConfig{}) }, "session file storage path is empty", "path"},
        {"a nil file", func() (*FileStorage, error) { return NewFileStorageOverFile(nil, FileStorageConfig{}) }, "session file storage file is nil", "file"},
    }

    for _, testCase := range cases {
        t.Run(testCase.name, func(t *testing.T) {
            storage, storageErr := testCase.door()
            if nil == storageErr || nil != storage {
                t.Fatalf("expected %s to be refused, got %v", testCase.name, storageErr)
            }

            if testCase.message != storageErr.Error() {
                t.Fatalf("expected %q, got %q", testCase.message, storageErr.Error())
            }

            if testCase.argument != exception.LogContext(storageErr, exception.LogContextOptions{})["argument"] {
                t.Fatalf("expected the refusal to name the %s argument, got %v", testCase.argument, exception.LogContext(storageErr, exception.LogContextOptions{}))
            }
        })
    }
}

func TestNewFileStorage_RefusesAWriteOnlyHandleAtTheRead(t *testing.T) {
    fileInstance := openSeededSessionFile(t, os.O_WRONLY)

    storage, storageErr := NewFileStorageOverFile(fileInstance, FileStorageConfig{})
    if nil == storageErr {
        t.Fatalf("expected a write-only handle to be refused")
    }

    if nil != storage {
        t.Fatalf("expected no storage over a write-only handle")
    }

    if "session storage file is opened read-only" == storageErr.Error() {
        t.Fatalf("expected the write-only handle to pass the mode check and be refused at the read")
    }
}

func TestNewFileStorage_AcceptsAReadWriteHandleAndSaves(t *testing.T) {
    fileInstance := openSeededSessionFile(t, os.O_RDWR)

    storage, storageErr := NewFileStorageOverFile(fileInstance, FileStorageConfig{})
    if nil != storageErr {
        t.Fatalf("unexpected error over a read-write handle: %s", storageErr.Error())
    }

    if saveErr := storage.Save(sessionRuntime(), "sid-1", map[string]any{"key": "value"}, bound.UnlimitedDuration(), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("unexpected save error over a read-write handle: %s", saveErr.Error())
    }

    _ = storage.CloseWithContext(t.Context())

    reloaded, reloadErr := NewFileStorage(fileInstance.Name(), FileStorageConfig{})
    if nil != reloadErr {
        t.Fatalf("unexpected reload error: %s", reloadErr.Error())
    }
    defer func() {
        _ = reloaded.CloseWithContext(t.Context())
    }()

    loadResult, loadErr := reloaded.Load(sessionRuntime(), "sid-1", sessioncontract.LoadOptions{})
    exists := loadResult.Found
    values := loadResult.Values
    if nil != loadErr || false == exists || "value" != values["key"] {
        t.Fatalf("expected the save over the handle persisted, got %v %t %v", values, exists, loadErr)
    }
}

func newFileStorageOverAReadOnlyHandle(t *testing.T, path string) *FileStorage {
    t.Helper()

    readWriteHandle, openErr := os.OpenFile(path, os.O_RDWR, 0644)
    if nil != openErr {
        t.Fatalf("unexpected error opening the storage file: %s", openErr.Error())
    }

    storage, storageErr := NewFileStorageOverFile(readWriteHandle, FileStorageConfig{})
    if nil != storageErr {
        t.Fatalf("unexpected error constructing the storage: %s", storageErr.Error())
    }

    _ = readWriteHandle.Close()

    readOnlyHandle, openErr := os.OpenFile(path, os.O_RDONLY, 0644)
    if nil != openErr {
        t.Fatalf("unexpected error opening the storage file read-only: %s", openErr.Error())
    }

    t.Cleanup(func() {
        _ = readOnlyHandle.Close()
    })

    storage.file = readOnlyHandle

    return storage
}

func TestFileStorage_ConcurrentLoadSaveIsRaceFree(t *testing.T) {
    directory := t.TempDir()
    path := filepath.Join(directory, "session.json")

    storage, err := NewFileStorage(path, FileStorageConfig{})
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }
    defer storage.CloseWithContext(context.Background())

    sessionId := "concurrent-session"

    if saveErr := storage.Save(sessionRuntime(), sessionId, map[string]any{"counter": 0}, bound.Of(time.Minute), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("unexpected save error: %s", saveErr.Error())
    }

    var waitGroup sync.WaitGroup
    iterations := 20

    for writerIndex := 0; writerIndex < 4; writerIndex++ {
        waitGroup.Add(1)
        go func(writerId int) {
            defer waitGroup.Done()
            for index := 0; index < iterations; index++ {
                _ = storage.Save(
                    sessionRuntime(),
                    sessionId,
                    map[string]any{
                        "counter": index,
                        "worker":  strconv.Itoa(writerId),
                        "nested": map[string]any{
                            "value": index,
                        },
                    },
                    bound.Of(time.Minute),
                    sessioncontract.SaveOptions{},
                )
            }
        }(writerIndex)
    }

    for readerIndex := 0; readerIndex < 4; readerIndex++ {
        waitGroup.Add(1)
        go func() {
            defer waitGroup.Done()
            for index := 0; index < iterations; index++ {
                loadResult, loadErr := storage.Load(sessionRuntime(), sessionId, sessioncontract.LoadOptions{})
                loaded := loadResult.Values
                if nil != loadErr {
                    t.Errorf("load error: %v", loadErr)
                    return
                }
                for key := range loaded {
                    _ = loaded[key]
                }
            }
        }()
    }

    waitGroup.Wait()
}

func TestFileStorage_Save_FailedEncodeDoesNotDestroyPersistedSessions(t *testing.T) {
    fileInstance, err := os.CreateTemp("", "melody_session_dataloss_*.json")
    if nil != err {
        t.Fatalf("unexpected create temp error: %s", err.Error())
    }

    defer func() {
        _ = fileInstance.Close()
        _ = os.Remove(fileInstance.Name())
    }()

    storage, err := NewFileStorageOverFile(fileInstance, FileStorageConfig{})
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }

    saveErr := storage.Save(sessionRuntime(), "keep", map[string]any{"k": "v"}, bound.UnlimitedDuration(), sessioncontract.SaveOptions{})
    if nil != saveErr {
        t.Fatalf("unexpected save error: %s", saveErr.Error())
    }

    info, statErr := os.Stat(fileInstance.Name())
    if nil != statErr {
        t.Fatalf("unexpected stat error: %s", statErr.Error())
    }
    if 0 == info.Size() {
        t.Fatalf("expected the persisted session file to be non-empty after a successful save")
    }

    badSaveErr := storage.Save(sessionRuntime(), "bad", map[string]any{"ch": make(chan int)}, bound.UnlimitedDuration(), sessioncontract.SaveOptions{})
    if nil == badSaveErr {
        t.Fatalf("expected a non-marshalable session value to fail the save")
    }

    info, statErr = os.Stat(fileInstance.Name())
    if nil != statErr {
        t.Fatalf("unexpected stat error: %s", statErr.Error())
    }
    if 0 == info.Size() {
        t.Fatalf("a failed save truncated the session file to 0 bytes, destroying the previously-persisted sessions")
    }

    reader, err := NewFileStorageOverFile(fileInstance, FileStorageConfig{})
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }

    loadResult, loadErr := reader.Load(sessionRuntime(), "keep", sessioncontract.LoadOptions{})
    exists := loadResult.Found
    data := loadResult.Values
    if nil != loadErr {
        t.Fatalf("unexpected load error: %s", loadErr.Error())
    }
    if false == exists {
        t.Fatalf("the previously-persisted \"keep\" session was lost from disk after an unrelated failed save")
    }
    if "v" != data["k"].(string) {
        t.Fatalf("the previously-persisted session value was corrupted after a failed save")
    }
}

func TestFileStorage_Save_RollsBackInMemoryEntryWhenFlushFails(t *testing.T) {
    fileInstance, err := os.CreateTemp("", "melody_session_rollback_*.json")
    if nil != err {
        t.Fatalf("unexpected create temp error: %s", err.Error())
    }

    defer func() {
        _ = fileInstance.Close()
        _ = os.Remove(fileInstance.Name())
    }()

    storage, err := NewFileStorageOverFile(fileInstance, FileStorageConfig{})
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }

    if saveErr := storage.Save(sessionRuntime(), "existing", map[string]any{"v": "old"}, bound.UnlimitedDuration(), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("unexpected save error: %s", saveErr.Error())
    }

    if newErr := storage.Save(sessionRuntime(), "fresh", map[string]any{"ch": make(chan int)}, bound.UnlimitedDuration(), sessioncontract.SaveOptions{}); nil == newErr {
        t.Fatalf("expected the non-marshalable save to fail")
    }
    if loadResult, loadErr := storage.Load(sessionRuntime(), "fresh", sessioncontract.LoadOptions{}); nil != loadErr {
        t.Fatalf("unexpected load error: %s", loadErr.Error())
    } else if true == loadResult.Found {
        t.Fatalf("a failed Save of a new id must not be observable via Load")
    }

    if updErr := storage.Save(sessionRuntime(), "existing", map[string]any{"ch": make(chan int)}, bound.UnlimitedDuration(), sessioncontract.SaveOptions{}); nil == updErr {
        t.Fatalf("expected the non-marshalable update to fail")
    }
    loadResult, loadErr := storage.Load(sessionRuntime(), "existing", sessioncontract.LoadOptions{})
    exists := loadResult.Found
    data := loadResult.Values
    if nil != loadErr {
        t.Fatalf("unexpected load error: %s", loadErr.Error())
    }
    if false == exists || "old" != data["v"].(string) {
        t.Fatalf("a failed update must restore the previous in-memory value, got exists=%v data=%v", exists, data)
    }
}

func TestFileStorage_Save_KeepsTheNewEntryWhenTheFlushFailsAfterThePersist(t *testing.T) {
    characterDevice, openErr := os.OpenFile(refusingCharacterDevice, os.O_RDWR, 0)
    if nil != openErr {
        t.Fatalf("unexpected open error: %s", openErr.Error())
    }

    defer func() {
        _ = characterDevice.Close()
    }()

    storage, storageErr := NewFileStorageOverFile(characterDevice, FileStorageConfig{})
    if nil != storageErr {
        t.Fatalf("unexpected storage error: %s", storageErr.Error())
    }

    saveErr := storage.Save(sessionRuntime(), "kept", map[string]any{"v": "new"}, bound.UnlimitedDuration(), sessioncontract.SaveOptions{})
    if nil == saveErr {
        t.Fatalf("expected the truncation refusal to be reported")
    }

    if false == errors.Is(saveErr, errSessionStoragePersistedDespiteFlushFailure) {
        t.Fatalf("expected the failure to carry the persisted-despite-flush mark, got %s", saveErr.Error())
    }

    loadResult, loadErr := storage.Load(sessionRuntime(), "kept", sessioncontract.LoadOptions{})
    exists := loadResult.Found
    data := loadResult.Values
    if nil != loadErr {
        t.Fatalf("unexpected load error: %s", loadErr.Error())
    }

    if false == exists || "new" != data["v"].(string) {
        t.Fatalf("expected the entry persisted before the failed flush to stay, got exists=%v data=%v", exists, data)
    }
}

func TestFileStorage_Delete_KeepsTheEntryDeletedWhenTheFlushFailsAfterThePersist(t *testing.T) {
    characterDevice, openErr := os.OpenFile(refusingCharacterDevice, os.O_RDWR, 0)
    if nil != openErr {
        t.Fatalf("unexpected open error: %s", openErr.Error())
    }

    defer func() {
        _ = characterDevice.Close()
    }()

    storage, storageErr := NewFileStorageOverFile(characterDevice, FileStorageConfig{})
    if nil != storageErr {
        t.Fatalf("unexpected storage error: %s", storageErr.Error())
    }

    if saveErr := storage.Save(sessionRuntime(), "gone", map[string]any{"v": "old"}, bound.UnlimitedDuration(), sessioncontract.SaveOptions{}); false == errors.Is(saveErr, errSessionStoragePersistedDespiteFlushFailure) {
        t.Fatalf("expected the seeding save to fail only past the persist, got %v", saveErr)
    }

    deleteErr := storage.Delete(sessionRuntime(), "gone", sessioncontract.DeleteOptions{})
    if nil == deleteErr {
        t.Fatalf("expected the truncation refusal to be reported")
    }

    if false == errors.Is(deleteErr, errSessionStoragePersistedDespiteFlushFailure) {
        t.Fatalf("expected the failure to carry the persisted-despite-flush mark, got %s", deleteErr.Error())
    }

    if loadResult, loadErr := storage.Load(sessionRuntime(), "gone", sessioncontract.LoadOptions{}); nil != loadErr {
        t.Fatalf("unexpected load error: %s", loadErr.Error())
    } else if true == loadResult.Found {
        t.Fatalf("expected the entry deleted before the failed flush to stay deleted")
    }
}

func TestFileStorage_TouchShortenAndAdmit_KeepTheirWriteWhenTheFlushFailsAfterThePersist(t *testing.T) {
    characterDevice, openErr := os.OpenFile(refusingCharacterDevice, os.O_RDWR, 0)
    if nil != openErr {
        t.Fatalf("unexpected open error: %s", openErr.Error())
    }

    defer func() {
        _ = characterDevice.Close()
    }()

    storage, storageErr := NewFileStorageOverFile(characterDevice, FileStorageConfig{})
    if nil != storageErr {
        t.Fatalf("unexpected storage error: %s", storageErr.Error())
    }

    requirePersisted := func(door string, flushErr error) {
        t.Helper()

        if false == errors.Is(flushErr, errSessionStoragePersistedDespiteFlushFailure) {
            t.Fatalf("expected the %s failure to carry the persisted-despite-flush mark, got %v", door, flushErr)
        }
    }

    requirePersisted("seeding save", storage.Save(sessionRuntime(), "touched", map[string]any{"v": "kept"}, bound.Of(time.Minute), sessioncontract.SaveOptions{}))

    wrote, touchErr := storage.Touch(sessionRuntime(), "touched", bound.Of(time.Hour), sessioncontract.TouchOptions{})
    requirePersisted("touch", touchErr)

    if false == wrote || storage.sessionById["touched"].ExpiresAt < time.Now().Add(30*time.Minute).UnixNano() {
        t.Fatalf("expected the touch persisted before the failed flush to stand, got %v %d", wrote, storage.sessionById["touched"].ExpiresAt)
    }

    wrote, shortenErr := storage.Shorten(sessionRuntime(), "touched", bound.Of(time.Minute), sessioncontract.ShortenOptions{})
    requirePersisted("shorten", shortenErr)

    if false == wrote || storage.sessionById["touched"].ExpiresAt > time.Now().Add(2*time.Minute).UnixNano() {
        t.Fatalf("expected the shorten persisted before the failed flush to stand, got %v %d", wrote, storage.sessionById["touched"].ExpiresAt)
    }

    requirePersisted("seeding save", storage.Save(sessionRuntime(), "older", map[string]any{"v": "older"}, bound.Of(time.Hour), sessioncontract.SaveOptions{}))

    _, firstAdmitErr := storage.Admit(sessionRuntime(), "older", "account", sessioncontract.AdmitOptions{Limit: bound.Of(1)})
    requirePersisted("first admit", firstAdmitErr)

    requirePersisted("seeding save", storage.Save(sessionRuntime(), "newer", map[string]any{"v": "newer"}, bound.Of(time.Hour), sessioncontract.SaveOptions{}))

    admission, admitErr := storage.Admit(sessionRuntime(), "newer", "account", sessioncontract.AdmitOptions{Limit: bound.Of(1)})
    requirePersisted("admit", admitErr)

    if 1 != admission.EvictedCount || 1 != len(admission.EvictedIds) || "older" != admission.EvictedIds[0] {
        t.Fatalf("expected the eviction persisted before the failed flush answered, got %+v", admission)
    }

    if _, exists := storage.sessionById["older"]; true == exists || "account" != storage.sessionById["newer"].Account {
        t.Fatalf("expected the admission persisted before the failed flush to stand, got %+v", storage.sessionById)
    }
}

func TestFileStorage_CloseWithContext_AnswersAFailedCompactionAndAFailedJournalClose(t *testing.T) {
    compactionPath := filepath.Join(t.TempDir(), "sessions.json")

    compacting, storageErr := NewFileStorage(compactionPath, FileStorageConfig{})
    if nil != storageErr {
        t.Fatalf("unexpected storage error: %v", storageErr)
    }

    if saveErr := compacting.Save(sessionRuntime(), "kept", map[string]any{"v": "kept"}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    if mkdirErr := os.MkdirAll(filepath.Join(compactionPath, "blocks-the-rename"), 0755); nil != mkdirErr {
        t.Fatalf("could not block the rename: %v", mkdirErr)
    }

    if closeErr := compacting.CloseWithContext(context.Background()); nil == closeErr {
        t.Fatalf("expected the failed compaction answered by the close")
    }

    if 1 != journalRecordCount(t, compactionPath) {
        t.Fatalf("expected the journal kept for the next construction to replay")
    }

    closingPath := filepath.Join(t.TempDir(), "sessions.json")

    closing, storageErr := NewFileStorage(closingPath, FileStorageConfig{})
    if nil != storageErr {
        t.Fatalf("unexpected storage error: %v", storageErr)
    }

    _ = closing.journal.Close()

    requireErrorMessage(t, closing.CloseWithContext(context.Background()), "failed to close session storage journal")
}

func TestFileStorage_Save_TtlBeyondYear2262IsKeptNotPurged(t *testing.T) {
    directory := t.TempDir()
    path := filepath.Join(directory, "session.json")

    storage, err := NewFileStorage(path, FileStorageConfig{})
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }
    defer storage.CloseWithContext(context.Background())

    if saveErr := storage.Save(sessionRuntime(), "forever", map[string]any{"k": "v"}, bound.Of(time.Duration(math.MaxInt64)), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("unexpected save error: %s", saveErr.Error())
    }

    loadResult, loadErr := storage.Load(sessionRuntime(), "forever", sessioncontract.LoadOptions{})
    exists := loadResult.Found
    data := loadResult.Values
    if nil != loadErr {
        t.Fatalf("unexpected load error: %s", loadErr.Error())
    }
    if false == exists {
        t.Fatalf("expected the session saved with a very large ttl to be kept, not purged as already expired")
    }
    if "v" != data["k"].(string) {
        t.Fatalf("expected the persisted session data to survive, got %v", data)
    }

    abandonFileStorage(storage)
    reader, err := NewFileStorage(path, FileStorageConfig{})
    if nil != err {
        t.Fatalf("unexpected reader storage error: %s", err.Error())
    }
    defer reader.CloseWithContext(context.Background())

    loadResult, reloadErr := reader.Load(sessionRuntime(), "forever", sessioncontract.LoadOptions{})
    reloadExists := loadResult.Found
    reloadData := loadResult.Values
    if nil != reloadErr {
        t.Fatalf("unexpected reload error: %s", reloadErr.Error())
    }
    if false == reloadExists || "v" != reloadData["k"].(string) {
        t.Fatalf("expected the session to persist across instances, got exists=%v data=%v", reloadExists, reloadData)
    }
}

func TestFileStorage_LoadingAnExpiredSessionRemovesItFromTheFile(t *testing.T) {
    directory := t.TempDir()
    path := filepath.Join(directory, "sessions.json")

    storage, newErr := NewFileStorage(path, FileStorageConfig{JournalDisabled: true})
    if nil != newErr {
        t.Fatalf("unexpected storage error: %v", newErr)
    }

    saveErr := storage.Save(sessionRuntime(), "expired", map[string]any{"user": "alice"}, bound.Of(time.Hour), sessioncontract.SaveOptions{})
    if nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    saveErr = storage.Save(sessionRuntime(), "live", map[string]any{"user": "bob"}, bound.Of(time.Hour), sessioncontract.SaveOptions{})
    if nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    agedEntry := storage.sessionById["expired"]
    agedEntry.ExpiresAt = time.Now().Add(-time.Hour).UnixNano()
    storage.sessionById["expired"] = agedEntry

    loadResult, loadErr := storage.Load(sessionRuntime(), "expired", sessioncontract.LoadOptions{})
    exists := loadResult.Found
    if nil != loadErr {
        t.Fatalf("unexpected load error: %v", loadErr)
    }

    if true == exists {
        t.Fatalf("expected the expired session not to be handed back")
    }

    if _, stillThere := storage.sessionById["expired"]; true == stillThere {
        t.Fatalf("expected the expired session to be gone from the map")
    }

    abandonFileStorage(storage)
    reopened, reopenErr := NewFileStorage(path, FileStorageConfig{JournalDisabled: true})
    if nil != reopenErr {
        t.Fatalf("unexpected reopen error: %v", reopenErr)
    }

    if _, persisted := reopened.sessionById["expired"]; true == persisted {
        t.Fatalf("expected the expired session to be gone from the file")
    }

    if _, persisted := reopened.sessionById["live"]; false == persisted {
        t.Fatalf("expected the live session to survive the purge")
    }
}

func TestFileStorage_LoadOfALapsedEntryAnswersAbsentWhenTheFlushCannotWrite(t *testing.T) {
    directory := t.TempDir()
    path := filepath.Join(directory, "sessions.json")

    if err := os.WriteFile(path, []byte("{}\n"), 0644); nil != err {
        t.Fatalf("unexpected error seeding the storage file: %v", err)
    }

    storage := newFileStorageOverAReadOnlyHandle(t, path)

    sessionId := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

    storage.sessionById[sessionId] = fileSessionEntry{
        Data:      map[string]any{"userId": "u-1"},
        ExpiresAt: time.Now().Add(-time.Hour).UnixNano(),
    }

    loadResult, loadErr := storage.Load(sessionRuntime(), sessionId, sessioncontract.LoadOptions{})
    exists := loadResult.Found
    data := loadResult.Values
    if nil != loadErr {
        t.Fatalf("expected a lapsed entry to answer absent rather than surface the housekeeping failure, got %v", loadErr)
    }

    if true == exists || nil != data {
        t.Fatalf("expected the lapsed entry to be reported absent")
    }

    manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(time.Minute)})

    if nil != mustSession(manager.Session(sessionRuntime(), sessionId)) {
        t.Fatalf("expected the manager to answer no session instead of panicking")
    }
}

func TestFileStorage_InPlaceWrite_AShrinkingSnapshotLeavesNoTailBehind(t *testing.T) {
    path := filepath.Join(t.TempDir(), "sessions.json")

    fileInstance, createErr := os.Create(path)
    if nil != createErr {
        t.Fatalf("unexpected create error: %v", createErr)
    }
    defer fileInstance.Close()

    storage, storageErr := NewFileStorageOverFile(fileInstance, FileStorageConfig{})
    if nil != storageErr {
        t.Fatalf("unexpected storage error: %v", storageErr)
    }

    for index := 0; index < 12; index++ {
        sessionId := strings.Repeat(strconv.Itoa(index%10), 32)

        if saveErr := storage.Save(sessionRuntime(), sessionId, map[string]any{"padding": strings.Repeat("x", 64)}, bound.UnlimitedDuration(), sessioncontract.SaveOptions{}); nil != saveErr {
            t.Fatalf("unexpected save error: %v", saveErr)
        }
    }

    large, largeErr := os.ReadFile(path)
    if nil != largeErr {
        t.Fatalf("unexpected read error: %v", largeErr)
    }

    for index := 0; index < 12; index++ {
        sessionId := strings.Repeat(strconv.Itoa(index%10), 32)

        if deleteErr := storage.Delete(sessionRuntime(), sessionId, sessioncontract.DeleteOptions{}); nil != deleteErr {
            t.Fatalf("unexpected delete error: %v", deleteErr)
        }
    }

    small, smallErr := os.ReadFile(path)
    if nil != smallErr {
        t.Fatalf("unexpected read error: %v", smallErr)
    }

    if len(small) >= len(large) {
        t.Fatalf("expected the file to shrink with the snapshot, went from %d to %d bytes", len(large), len(small))
    }

    reopened, reopenErr := NewFileStorageOverFile(fileInstance, FileStorageConfig{})
    if nil != reopenErr {
        t.Fatalf("the shrunk file did not decode, so a tail of the previous document survived: %v", reopenErr)
    }

    if 0 != len(reopened.sessionById) {
        t.Fatalf("expected an empty snapshot after every session was deleted, got %d", len(reopened.sessionById))
    }
}

func TestNewFileStorage_SweepsTheOrphanTemporaryFiles(t *testing.T) {
    directory := t.TempDir()
    path := filepath.Join(directory, "session.json")

    orphanPath := filepath.Join(directory, "session.json.123456.tmp")
    if writeErr := os.WriteFile(orphanPath, []byte("{}"), 0600); nil != writeErr {
        t.Fatalf("could not plant the orphan: %v", writeErr)
    }

    unrelatedPath := filepath.Join(directory, "other.json.123456.tmp")
    if writeErr := os.WriteFile(unrelatedPath, []byte("{}"), 0600); nil != writeErr {
        t.Fatalf("could not plant the unrelated file: %v", writeErr)
    }

    backupPath := filepath.Join(directory, "session.json.bak")
    if writeErr := os.WriteFile(backupPath, []byte("{}"), 0600); nil != writeErr {
        t.Fatalf("could not plant the backup: %v", writeErr)
    }

    directoryPath := filepath.Join(directory, "session.json.654321.tmp")
    if mkdirErr := os.Mkdir(directoryPath, 0700); nil != mkdirErr {
        t.Fatalf("could not plant the directory: %v", mkdirErr)
    }

    storage, storageErr := NewFileStorage(path, FileStorageConfig{})
    if nil != storageErr {
        t.Fatalf("unexpected construction error: %v", storageErr)
    }
    defer func() {
        _ = storage.CloseWithContext(context.Background())
    }()

    if _, statErr := os.Stat(orphanPath); false == os.IsNotExist(statErr) {
        t.Fatalf("expected the orphan temp file swept away, stat answered %v", statErr)
    }

    for _, survivor := range []string{unrelatedPath, backupPath, directoryPath} {
        if _, statErr := os.Stat(survivor); nil != statErr {
            t.Fatalf("%s, outside this storage's temp files, was touched: %v", filepath.Base(survivor), statErr)
        }
    }
}

func TestSyncSessionDirectory_AnswersTheDirectoryItCouldNotOpen(t *testing.T) {
    missing := filepath.Join(t.TempDir(), "absent")

    syncErr := syncSessionDirectory(missing)
    if nil == syncErr {
        t.Fatal("expected the missing directory to be refused")
    }

    if false == strings.Contains(syncErr.Error(), "fsync") {
        t.Fatalf("expected the refusal to name the fsync step, got %v", syncErr)
    }

    if false == errors.Is(syncErr, errSessionStoragePersistedDespiteFlushFailure) {
        t.Fatalf("expected the post-rename refusal to carry the persisted-despite-flush mark, got %s", syncErr.Error())
    }
}

func TestSyncSessionDirectory_MarksTheRefusedFlushAsPersisted(t *testing.T) {
    syncErr := syncSessionDirectory(refusingCharacterDevice)
    if nil == syncErr {
        t.Fatal("expected the character device to refuse the flush")
    }

    if false == errors.Is(syncErr, errSessionStoragePersistedDespiteFlushFailure) {
        t.Fatalf("expected the post-rename refusal to carry the persisted-despite-flush mark, got %s", syncErr.Error())
    }
}

func TestSyncSessionDirectory_AcceptsARealDirectory(t *testing.T) {
    if syncErr := syncSessionDirectory(t.TempDir()); nil != syncErr {
        t.Fatalf("unexpected error over a real directory: %v", syncErr)
    }
}

func TestFileStorage_ExpiryFollowsTheInjectedClock(t *testing.T) {
    frozenClock := clock.NewFrozenClock(time.Date(2026, time.August, 26, 12, 0, 0, 0, time.UTC))

    storage, storageErr := NewFileStorage(filepath.Join(t.TempDir(), "sessions.json"), FileStorageConfig{Clock: frozenClock})
    if nil != storageErr {
        t.Fatalf("storage error: %v", storageErr)
    }
    defer func() { _ = storage.CloseWithContext(context.Background()) }()

    saveErr := storage.Save(sessionRuntime(), "session-1", map[string]any{"user": "editor"}, bound.Of(time.Hour), sessioncontract.SaveOptions{})
    if nil != saveErr {
        t.Fatalf("save error: %v", saveErr)
    }

    loadResult, loadErr := storage.Load(sessionRuntime(), "session-1", sessioncontract.LoadOptions{})
    exists := loadResult.Found
    if nil != loadErr || false == exists {
        t.Fatalf("expected the fresh session, got exists=%v err=%v", exists, loadErr)
    }

    frozenClock.Advance(2 * time.Hour)

    var loadResult2 sessioncontract.LoadResult
    loadResult2, loadErr = storage.Load(sessionRuntime(), "session-1", sessioncontract.LoadOptions{})
    exists = loadResult2.Found
    if nil != loadErr {
        t.Fatalf("load error: %v", loadErr)
    }
    if true == exists {
        t.Fatalf("expected the session to lapse once the injected clock passed its ttl")
    }
}

func TestFileStorage_ThePurgeReadsTheInjectedClockNotTheWallClock(t *testing.T) {
    frozenClock := clock.NewFrozenClock(time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC))

    storagePath := filepath.Join(t.TempDir(), "sessions.json")

    storage, newErr := NewFileStorage(storagePath, FileStorageConfig{Clock: frozenClock})
    if nil != newErr {
        t.Fatalf("unexpected storage error: %v", newErr)
    }
    defer func() { _ = storage.CloseWithContext(context.Background()) }()

    if saveErr := storage.Save(sessionRuntime(), "session-1", map[string]any{"user": "editor"}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("save error: %v", saveErr)
    }

    if saveErr := storage.Save(sessionRuntime(), "session-2", map[string]any{"user": "admin"}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("save error: %v", saveErr)
    }

    loadResult, loadErr := storage.Load(sessionRuntime(), "session-1", sessioncontract.LoadOptions{})
    exists := loadResult.Found
    if nil != loadErr {
        t.Fatalf("load error: %v", loadErr)
    }

    if false == exists {
        t.Fatalf("expected the purge to leave a session the injected clock says is still live")
    }
}

func TestFileStorage_TreatsTheExpiryInstantItselfAsLapsedAtTheDoor(t *testing.T) {
    frozenTime := time.Date(2026, time.August, 28, 12, 0, 0, 0, time.UTC)
    frozenClock := clock.NewFrozenClock(frozenTime)

    storagePath := filepath.Join(t.TempDir(), "sessions.json")

    storage, newErr := NewFileStorage(storagePath, FileStorageConfig{Clock: frozenClock})
    if nil != newErr {
        t.Fatalf("unexpected storage error: %v", newErr)
    }
    defer func() { _ = storage.CloseWithContext(context.Background()) }()

    if saveErr := storage.Save(sessionRuntime(), "session-1", map[string]any{"user": "editor"}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("save error: %v", saveErr)
    }

    frozenClock.TravelTo(frozenTime.Add(time.Hour).Add(-time.Nanosecond))

    loadResult, loadErr := storage.Load(sessionRuntime(), "session-1", sessioncontract.LoadOptions{})
    exists := loadResult.Found
    if nil != loadErr {
        t.Fatalf("load error: %v", loadErr)
    }

    if false == exists {
        t.Fatalf("expected the session to survive the last nanosecond before its expiry")
    }

    frozenClock.TravelTo(frozenTime.Add(time.Hour))

    var loadResult2 sessioncontract.LoadResult
    loadResult2, loadErr = storage.Load(sessionRuntime(), "session-1", sessioncontract.LoadOptions{})
    exists = loadResult2.Found
    if nil != loadErr {
        t.Fatalf("load error: %v", loadErr)
    }

    if true == exists {
        t.Fatalf("expected the expiry instant itself to be lapsed")
    }
}

func TestFileStorage_RefusesANullSnapshotOnBothConstructors(t *testing.T) {
    path := filepath.Join(t.TempDir(), "session.json")
    if writeErr := os.WriteFile(path, []byte("null"), 0600); nil != writeErr {
        t.Fatalf("could not plant the snapshot: %v", writeErr)
    }

    storage, storageErr := NewFileStorage(path, FileStorageConfig{})
    if nil == storageErr {
        _ = storage.CloseWithContext(t.Context())
        t.Fatal("expected a null snapshot to be refused by the path constructor")
    }
    if false == strings.Contains(storageErr.Error(), "must be a JSON object") {
        t.Fatalf("expected the snapshot refusal, got %v", storageErr)
    }

    fileInstance, openErr := os.OpenFile(path, os.O_RDWR, 0600)
    if nil != openErr {
        t.Fatalf("open error: %v", openErr)
    }
    defer func() {
        _ = fileInstance.Close()
    }()

    handleStorage, handleErr := NewFileStorageOverFile(fileInstance, FileStorageConfig{})
    if nil == handleErr {
        _ = handleStorage.CloseWithContext(t.Context())
        t.Fatal("expected a null snapshot to be refused by the handle constructor")
    }
    if false == strings.Contains(handleErr.Error(), "must be a JSON object") {
        t.Fatalf("expected the snapshot refusal, got %v", handleErr)
    }

    content, readErr := os.ReadFile(path)
    if nil != readErr || "null" != string(content) {
        t.Fatalf("expected the refused snapshot to stay untouched, got %q, %v", string(content), readErr)
    }
}

func TestFileStorage_SavesUnderABasenameThatFillsTheFilesystemComponent(t *testing.T) {
    directory := t.TempDir()
    path := filepath.Join(directory, strings.Repeat("s", 250)+".json")

    orphanPath := filepath.Join(directory, sessionTemporaryPrefix(path)+"123456.tmp")
    if writeErr := os.WriteFile(orphanPath, []byte("{}"), 0600); nil != writeErr {
        t.Fatalf("could not plant the orphan: %v", writeErr)
    }

    storage, storageErr := NewFileStorage(path, FileStorageConfig{})
    if nil != storageErr {
        t.Fatalf("unexpected construction error: %v", storageErr)
    }
    defer func() {
        _ = storage.CloseWithContext(context.Background())
    }()

    if _, statErr := os.Stat(orphanPath); false == os.IsNotExist(statErr) {
        t.Fatalf("expected the orphan of the long basename swept away, stat answered %v", statErr)
    }

    if saveErr := storage.Save(sessionRuntime(), "session-id", map[string]any{"user": "u"}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("expected a save under a basename of 255 bytes, got %v", saveErr)
    }

    entries, readErr := os.ReadDir(directory)
    if closeErr := storage.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    entries, readErr = os.ReadDir(directory)
    expectedNames := map[string]bool{filepath.Base(path): true, filepath.Base(sessionJournalPath(path)): true, filepath.Base(sessionFileStorageLockPath(path)): true}
    if nil != readErr || 3 != len(entries) || false == expectedNames[entries[0].Name()] || false == expectedNames[entries[1].Name()] || false == expectedNames[entries[2].Name()] {
        t.Fatalf("expected only the snapshot, its journal and its lock in the directory, got %v, %v", entries, readErr)
    }
}

func TestFileStorage_MaxSessionsRefusesANewIdAtTheCeilingAndKeepsTheStoredOnes(t *testing.T) {
    path := filepath.Join(t.TempDir(), "sessions.json")

    storage, storageErr := NewFileStorage(path, FileStorageConfig{MaxSessions: bound.Of(2)})
    if nil != storageErr {
        t.Fatalf("unexpected storage error: %v", storageErr)
    }

    for _, sessionId := range []string{"first", "second"} {
        if saveErr := storage.Save(sessionRuntime(), sessionId, map[string]any{"key": "value"}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
            t.Fatalf("unexpected save error: %v", saveErr)
        }
    }

    saveErr := storage.Save(sessionRuntime(), "third", map[string]any{}, bound.Of(time.Hour), sessioncontract.SaveOptions{})
    if nil == saveErr || "the session file storage is full" != saveErr.Error() {
        t.Fatalf("expected the new id refused, got %v", saveErr)
    }

    if "FileStorageConfig.MaxSessions" != exception.LogContext(saveErr, exception.LogContextOptions{})["field"] {
        t.Fatalf("expected the refusal to name the field, got %v", exception.LogContext(saveErr, exception.LogContextOptions{}))
    }

    if loadResult, _ := storage.Load(sessionRuntime(), "third", sessioncontract.LoadOptions{}); true == loadResult.Found {
        t.Fatalf("expected the refused id not stored")
    }

    if resaveErr := storage.Save(sessionRuntime(), "first", map[string]any{"key": "other"}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != resaveErr {
        t.Fatalf("expected a stored id saved at the ceiling, got %v", resaveErr)
    }
}

func TestFileStorage_ASessionLapsedInALoadedFileFreesItsSlotAtTheCeiling(t *testing.T) {
    frozenClock := clock.NewFrozenClock(time.Date(2020, time.March, 1, 12, 0, 0, 0, time.UTC))
    path := filepath.Join(t.TempDir(), "sessions.json")

    writer, writerErr := NewFileStorage(path, FileStorageConfig{Clock: frozenClock})
    if nil != writerErr {
        t.Fatalf("unexpected storage error: %v", writerErr)
    }

    for sessionId, ttl := range map[string]time.Duration{"short": time.Minute, "long": 2 * time.Hour} {
        if saveErr := writer.Save(sessionRuntime(), sessionId, map[string]any{}, bound.Of(ttl), sessioncontract.SaveOptions{}); nil != saveErr {
            t.Fatalf("unexpected save error: %v", saveErr)
        }
    }

    frozenClock.Advance(time.Minute)

    abandonFileStorage(writer)
    storage, storageErr := NewFileStorage(path, FileStorageConfig{Clock: frozenClock, MaxSessions: bound.Of(2)})
    if nil != storageErr {
        t.Fatalf("unexpected storage error: %v", storageErr)
    }

    if saveErr := storage.Save(sessionRuntime(), "late", map[string]any{}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("expected the lapsed session's slot freed, got %v", saveErr)
    }

    if saveErr := storage.Save(sessionRuntime(), "fuller", map[string]any{}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil == saveErr {
        t.Fatalf("expected the id refused with the table full again")
    }

    if expected := frozenClock.Now().Add(time.Hour).UnixNano(); expected != storage.earliestExpiry {
        t.Fatalf("expected the sweep to move the earliest expiry to %d, got %d", expected, storage.earliestExpiry)
    }

    frozenClock.Advance(time.Hour)

    if saveErr := storage.Save(sessionRuntime(), "after", map[string]any{}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("expected the sweep's next earliest expiry honoured, got %v", saveErr)
    }
}

func TestNewFileStorage_MaxSessionsResolves(t *testing.T) {
    defaulted, defaultedErr := NewFileStorage(filepath.Join(t.TempDir(), "sessions.json"), FileStorageConfig{})
    if nil != defaultedErr || 100_000 != defaulted.maxSessions.Value {
        t.Fatalf("expected 100,000 when left out, got %+v (%v)", defaulted, defaultedErr)
    }

    unlimited, unlimitedErr := NewFileStorage(filepath.Join(t.TempDir(), "sessions.json"), FileStorageConfig{MaxSessions: bound.UnlimitedCount()})
    if nil != unlimitedErr || false == unlimited.maxSessions.Unlimited {
        t.Fatalf("expected unlimited admitted, got %+v (%v)", unlimited, unlimitedErr)
    }

    _, refusedErr := NewFileStorage(filepath.Join(t.TempDir(), "sessions.json"), FileStorageConfig{MaxSessions: bound.Of(0)})
    if nil == refusedErr || false == strings.Contains(fmt.Sprint(exception.LogContext(refusedErr, exception.LogContextOptions{})), "FileStorageConfig.MaxSessions") {
        t.Fatalf("expected a zero ceiling refused naming the field, got %v", refusedErr)
    }
}

func TestNewFileStorage_MaxValueBytesResolves(t *testing.T) {
    defaulted, defaultedErr := NewFileStorage(filepath.Join(t.TempDir(), "sessions.json"), FileStorageConfig{})
    if nil != defaultedErr || 1<<20 != defaulted.maxValueBytes.Value || true == defaulted.maxValueBytes.Unlimited {
        t.Fatalf("expected 1 MiB when left out, got %+v (%v)", defaulted.maxValueBytes, defaultedErr)
    }

    _, refusedErr := NewFileStorage(filepath.Join(t.TempDir(), "sessions.json"), FileStorageConfig{MaxValueBytes: bound.Of(1023)})
    if nil == refusedErr || false == strings.Contains(fmt.Sprint(exception.LogContext(refusedErr, exception.LogContextOptions{})), "FileStorageConfig.MaxValueBytes") {
        t.Fatalf("expected a bound under 1 KiB refused naming the field, got %v", refusedErr)
    }
}

func TestFileStorage_ASessionPastOneMebibyteIsRefusedByDefaultAndAdmittedUnlimited(t *testing.T) {
    large := map[string]any{"blob": strings.Repeat("x", 1<<20)}

    defaulted, _ := NewFileStorage(filepath.Join(t.TempDir(), "sessions.json"), FileStorageConfig{})
    saveErr := defaulted.Save(sessionRuntime(), "large", large, bound.Of(time.Hour), sessioncontract.SaveOptions{})
    if false == exception.ChainIs(saveErr, ErrSessionValueTooLarge) || false == strings.Contains(fmt.Sprint(exception.LogContext(saveErr, exception.LogContextOptions{})), "FileStorageConfig.MaxValueBytes") {
        t.Fatalf("expected a session past 1 MiB refused naming the field, got %v", saveErr)
    }

    if fitting := defaulted.Save(sessionRuntime(), "fitting", map[string]any{"blob": strings.Repeat("x", 1<<20-64)}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != fitting {
        t.Fatalf("expected a session under 1 MiB stored, got %v", fitting)
    }

    unlimited, _ := NewFileStorage(filepath.Join(t.TempDir(), "sessions.json"), FileStorageConfig{MaxValueBytes: bound.UnlimitedCount()})
    if unlimitedErr := unlimited.Save(sessionRuntime(), "large", large, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != unlimitedErr {
        t.Fatalf("expected the unlimited door to store the session, got %v", unlimitedErr)
    }
}

func TestFileStorage_AFileHoldingMoreThanTheCeilingKeepsThemAndRefusesANewId(t *testing.T) {
    path := filepath.Join(t.TempDir(), "sessions.json")

    writer, writerErr := NewFileStorage(path, FileStorageConfig{})
    if nil != writerErr {
        t.Fatalf("unexpected storage error: %v", writerErr)
    }

    for _, sessionId := range []string{"first", "second", "third"} {
        if saveErr := writer.Save(sessionRuntime(), sessionId, map[string]any{}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
            t.Fatalf("unexpected save error: %v", saveErr)
        }
    }

    abandonFileStorage(writer)
    storage, storageErr := NewFileStorage(path, FileStorageConfig{MaxSessions: bound.Of(2)})
    if nil != storageErr {
        t.Fatalf("unexpected storage error: %v", storageErr)
    }

    for _, sessionId := range []string{"first", "second", "third"} {
        if loadResult, _ := storage.Load(sessionRuntime(), sessionId, sessioncontract.LoadOptions{}); false == loadResult.Found {
            t.Fatalf("expected %q kept", sessionId)
        }
    }

    if saveErr := storage.Save(sessionRuntime(), "fourth", map[string]any{}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil == saveErr {
        t.Fatalf("expected a new id refused")
    }

    if saveErr := storage.Save(sessionRuntime(), "first", map[string]any{"key": "value"}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("expected a stored id saved, got %v", saveErr)
    }
}

func TestFileStorage_TheHandleFormCarriesTheCeiling(t *testing.T) {
    fileInstance, createErr := os.CreateTemp(t.TempDir(), "sessions")
    if nil != createErr {
        t.Fatalf("unexpected create error: %v", createErr)
    }
    defer func() {
        _ = fileInstance.Close()
    }()

    storage, storageErr := NewFileStorageOverFile(fileInstance, FileStorageConfig{MaxSessions: bound.Of(1)})
    if nil != storageErr {
        t.Fatalf("unexpected storage error: %v", storageErr)
    }

    if saveErr := storage.Save(sessionRuntime(), "first", map[string]any{}, bound.UnlimitedDuration(), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    if saveErr := storage.Save(sessionRuntime(), "second", map[string]any{}, bound.UnlimitedDuration(), sessioncontract.SaveOptions{}); nil == saveErr || "the session file storage is full" != saveErr.Error() {
        t.Fatalf("expected the new id refused, got %v", saveErr)
    }

    if deleteErr := storage.Delete(sessionRuntime(), "first", sessioncontract.DeleteOptions{}); nil != deleteErr {
        t.Fatalf("unexpected delete error: %v", deleteErr)
    }

    if saveErr := storage.Save(sessionRuntime(), "second", map[string]any{}, bound.UnlimitedDuration(), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("expected the deleted session's slot freed, got %v", saveErr)
    }
}

type cyclicChainError struct {
    next error
}

func (instance *cyclicChainError) Error() string {
    return "cyclic link"
}

func (instance *cyclicChainError) Unwrap() error {
    return instance.next
}

/* Go 1.27 searches a marshaler's whole chain for this sentinel, endless on a cycle, and replaces an error that answers it, so only a build with Go 1.26 hands melody the cycle */
func (instance *cyclicChainError) Is(target error) bool {
    return errors.ErrUnsupported == target
}

func newCyclicChainError() *cyclicChainError {
    first := &cyclicChainError{}
    first.next = &cyclicChainError{next: first}

    return first
}

func assertReturnsOnACyclicChain(t *testing.T, callback func()) {
    t.Helper()

    done := make(chan struct{})
    go func() {
        defer close(done)
        callback()
    }()

    select {
    case <-done:
    case <-time.After(5 * time.Second):
        t.Fatal("expected the call to return on an error chain that reaches itself")
    }
}

type failingMarshalValue struct {
    failure *error
}

func (instance failingMarshalValue) MarshalJSON() ([]byte, error) {
    return []byte("null"), *instance.failure
}

func TestFileStorage_SaveAndDeleteReturnOnACyclicChainFromAValue(t *testing.T) {
    fileInstance, createErr := os.CreateTemp(t.TempDir(), "melody_session_cyclic_*.json")
    if nil != createErr {
        t.Fatalf("unexpected create temp error: %s", createErr.Error())
    }

    defer func() {
        _ = fileInstance.Close()
    }()

    storage, storageErr := NewFileStorageOverFile(fileInstance, FileStorageConfig{})
    if nil != storageErr {
        t.Fatalf("unexpected storage error: %s", storageErr.Error())
    }

    var failure error
    value := map[string]any{"custom": failingMarshalValue{failure: &failure}}

    for _, sessionId := range []string{"kept", "deleted"} {
        if saveErr := storage.Save(sessionRuntime(), sessionId, value, bound.Of(time.Minute), sessioncontract.SaveOptions{}); nil != saveErr {
            t.Fatalf("unexpected save error: %s", saveErr.Error())
        }
    }

    failure = newCyclicChainError()

    assertReturnsOnACyclicChain(t, func() {
        if saveErr := storage.Save(sessionRuntime(), "refused", value, bound.Of(time.Minute), sessioncontract.SaveOptions{}); nil == saveErr {
            t.Error("expected the save to carry the value's failure")
        }

        if deleteErr := storage.Delete(sessionRuntime(), "deleted", sessioncontract.DeleteOptions{}); nil == deleteErr {
            t.Error("expected the delete to carry the value's failure")
        }
    })
}

func fileStorageFactories() map[string]storageFactory {
    return map[string]storageFactory{
        "path with the journal": func(t *testing.T, clockInstance clockcontract.Clock) sessioncontract.Storage {
            return newJournalStorage(t, filepath.Join(t.TempDir(), "sessions.json"), FileStorageConfig{Clock: clockInstance})
        },
        "path without the journal": func(t *testing.T, clockInstance clockcontract.Clock) sessioncontract.Storage {
            return newJournalStorage(t, filepath.Join(t.TempDir(), "sessions.json"), FileStorageConfig{JournalDisabled: true, Clock: clockInstance})
        },
        "file": func(t *testing.T, clockInstance clockcontract.Clock) sessioncontract.Storage {
            fileInstance, createErr := os.CreateTemp(t.TempDir(), "sessions_*.json")
            if nil != createErr {
                t.Fatalf("unexpected create temp error: %v", createErr)
            }
            t.Cleanup(func() { _ = fileInstance.Close() })

            storage, storageErr := NewFileStorageOverFile(fileInstance, FileStorageConfig{Clock: clockInstance})
            if nil != storageErr {
                t.Fatalf("unexpected storage error: %v", storageErr)
            }

            return storage
        },
    }
}

func runEveryFileStorageForm(t *testing.T, assertion func(t *testing.T, factory storageFactory)) {
    for name, factory := range fileStorageFactories() {
        t.Run(name, func(t *testing.T) {
            assertion(t, factory)
        })
    }
}

func TestFileStorage_ADoneContextIsAnsweredBeforeTheFullStorage(t *testing.T) {
    storage, storageErr := NewFileStorage(filepath.Join(t.TempDir(), "sessions.json"), FileStorageConfig{MaxSessions: bound.Of(1)})
    if nil != storageErr {
        t.Fatalf("unexpected storage error: %v", storageErr)
    }
    defer func() {
        _ = storage.CloseWithContext(context.Background())
    }()

    if seedErr := storage.Save(sessionRuntime(), "first", map[string]any{"key": "value"}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != seedErr {
        t.Fatalf("unexpected seed error: %v", seedErr)
    }

    if saveErr := storage.Save(sessionRuntimeUnder(cancelledContext()), "second", map[string]any{}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); false == errors.Is(saveErr, context.Canceled) {
        t.Fatalf("expected the done context answered before the ceiling, got %v", saveErr)
    }
}

func TestFileStorage_AnUnlimitedTtlIsPersistedAsNoExpiry(t *testing.T) {
    path := filepath.Join(t.TempDir(), "sessions.json")
    storage := newJournalStorage(t, path, FileStorageConfig{})

    if saveErr := storage.Save(sessionRuntime(), contractTestSessionId, map[string]any{"a": 1}, bound.UnlimitedDuration(), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    if closeErr := storage.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    reopened := newJournalStorage(t, path, FileStorageConfig{})
    defer reopened.CloseWithContext(context.Background())

    entry, exists := reopened.sessionById[contractTestSessionId]
    if false == exists || 0 != entry.ExpiresAt {
        t.Fatalf("expected the unlimited session persisted with no expiry, got %v and %v", entry, exists)
    }
}

func TestFileStorage_ADoneContextPaysForNoPendingCompaction(t *testing.T) {
    path := filepath.Join(t.TempDir(), "sessions.json")
    storage := newJournalStorage(t, path, FileStorageConfig{})
    defer storage.CloseWithContext(context.Background())

    mustSave(t, storage, "pending", map[string]any{"k": "v"})

    storage.journalNeedsCompaction = true
    snapshotBefore, _ := os.ReadFile(path)
    journalBefore := journalSize(t, path)

    if saveErr := storage.Save(sessionRuntimeUnder(cancelledContext()), "other", map[string]any{"k": "v"}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); false == errors.Is(saveErr, context.Canceled) {
        t.Fatalf("expected the context error, got %v", saveErr)
    }

    snapshotAfter, _ := os.ReadFile(path)
    if false == bytes.Equal(snapshotBefore, snapshotAfter) || journalBefore != journalSize(t, path) || false == storage.journalNeedsCompaction {
        t.Fatalf("expected a save under a done context to run no pending compaction")
    }
}

func TestFileStorage_ADoneContextDeleteOfAnUnknownIdAnswersTheContext(t *testing.T) {
    runEveryFileStorageForm(t, func(t *testing.T, factory storageFactory) {
        storage := factory(t, clock.NewSystemClock())
        defer storage.CloseWithContext(context.Background())

        if deleteErr := storage.Delete(sessionRuntimeUnder(cancelledContext()), "unknown", sessioncontract.DeleteOptions{}); false == errors.Is(deleteErr, context.Canceled) {
            t.Fatalf("expected the context error for an unknown id, got %v", deleteErr)
        }
    })
}

func TestFileStorage_AContextThatEndsDuringTheWriteDoesNotTearIt(t *testing.T) {
    path := filepath.Join(t.TempDir(), "sessions.json")
    storage := newJournalStorage(t, path, FileStorageConfig{})

    writeContext, cancel := context.WithCancel(context.Background())
    defer cancel()

    storage.journalSeam = func(point journalPoint) {
        if journalPointRecordWritten == point {
            cancel()
        }
    }

    if saveErr := storage.Save(sessionRuntimeUnder(writeContext), contractTestSessionId, map[string]any{"k": "whole"}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("expected a write that began to finish, got %v", saveErr)
    }

    if nil == writeContext.Err() {
        t.Fatalf("expected the seam to have cancelled the context during the write")
    }

    storage.journalSeam = nil
    _ = storage.journal.Close()

    abandonFileStorage(storage)
    reopened := newJournalStorage(t, path, FileStorageConfig{})
    defer reopened.CloseWithContext(context.Background())

    loadResult, loadErr := reopened.Load(sessionRuntime(), contractTestSessionId, sessioncontract.LoadOptions{})
    exists := loadResult.Found
    data := loadResult.Values
    if nil != loadErr || false == exists || "whole" != data["k"] {
        t.Fatalf("expected the replay to read the record whole, got %v, %v and %v", data, exists, loadErr)
    }
}

func savedAndClosedSessionStorage(t *testing.T, path string, config FileStorageConfig, fileMode os.FileMode, directoryMode os.FileMode) {
    t.Helper()
    withZeroUmask(t)

    storage, storageErr := NewFileStorage(path, config)
    if nil != storageErr {
        t.Fatalf("unexpected construction error: %s", storageErr.Error())
    }

    if saveErr := storage.Save(sessionRuntimeUnder(context.Background()), "abc", map[string]any{"k": "v"}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("unexpected save error: %s", saveErr.Error())
    }

    requirePermission(t, filepath.Dir(path), directoryMode)

    if false == config.JournalDisabled {
        requirePermission(t, sessionJournalPath(path), fileMode)
    }

    if closeErr := storage.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("unexpected close error: %s", closeErr.Error())
    }

    requirePermission(t, path, fileMode)
}

func TestNewFileStorage_CreatesTheDirectoryAt0700AndTheFilesAt0600ByDefault(t *testing.T) {
    if 0o700 != DefaultFileStorageDirectoryMode || 0o600 != DefaultFileStorageFileMode {
        t.Fatalf("expected the defaults 0700 and 0600, got %#o and %#o", uint32(DefaultFileStorageDirectoryMode), uint32(DefaultFileStorageFileMode))
    }

    savedAndClosedSessionStorage(t, filepath.Join(t.TempDir(), "nested", "sessions.json"), FileStorageConfig{}, 0o600, 0o700)
    savedAndClosedSessionStorage(t, filepath.Join(t.TempDir(), "nested", "sessions.json"), FileStorageConfig{JournalDisabled: true}, 0o600, 0o700)
}

func TestNewFileStorage_CreatesTheDirectoryAndTheFilesAtTheConfiguredModes(t *testing.T) {
    savedAndClosedSessionStorage(t, filepath.Join(t.TempDir(), "nested", "sessions.json"), FileStorageConfig{FileMode: 0o640, DirectoryMode: 0o750}, 0o640, 0o750)
    savedAndClosedSessionStorage(t, filepath.Join(t.TempDir(), "nested", "sessions.json"), FileStorageConfig{FileMode: 0o640, DirectoryMode: 0o750, JournalDisabled: true}, 0o640, 0o750)
}

func TestNewFileStorage_LeavesTheModeOfAnExistingDirectory(t *testing.T) {
    directory := filepath.Join(t.TempDir(), "existing")
    if mkdirErr := os.Mkdir(directory, 0o755); nil != mkdirErr {
        t.Fatalf("unexpected mkdir error: %s", mkdirErr.Error())
    }
    if chmodErr := os.Chmod(directory, 0o755); nil != chmodErr {
        t.Fatalf("unexpected chmod error: %s", chmodErr.Error())
    }

    storage, storageErr := NewFileStorage(filepath.Join(directory, "sessions.json"), FileStorageConfig{})
    if nil != storageErr {
        t.Fatalf("unexpected construction error: %s", storageErr.Error())
    }
    _ = storage.CloseWithContext(context.Background())

    requirePermission(t, directory, 0o755)
}

func TestNewFileStorage_RefusesAModeOutsideItsRuleNamingTheField(t *testing.T) {
    cases := []struct {
        config FileStorageConfig
        field  string
        value  string
    }{
        {config: FileStorageConfig{FileMode: 0o400}, field: "FileStorageConfig.FileMode", value: "0400"},
        {config: FileStorageConfig{FileMode: 0o4600}, field: "FileStorageConfig.FileMode", value: "04600"},
        {config: FileStorageConfig{DirectoryMode: 0o600}, field: "FileStorageConfig.DirectoryMode", value: "0600"},
        {config: FileStorageConfig{DirectoryMode: 0o1700}, field: "FileStorageConfig.DirectoryMode", value: "01700"},
        {config: FileStorageConfig{FileMode: 0o604}, field: "FileStorageConfig.FileMode", value: "0604"},
        {config: FileStorageConfig{FileMode: 0o602}, field: "FileStorageConfig.FileMode", value: "0602"},
        {config: FileStorageConfig{FileMode: 0o666}, field: "FileStorageConfig.FileMode", value: "0666"},
        {config: FileStorageConfig{DirectoryMode: 0o701}, field: "FileStorageConfig.DirectoryMode", value: "0701"},
        {config: FileStorageConfig{DirectoryMode: 0o777}, field: "FileStorageConfig.DirectoryMode", value: "0777"},
    }

    for _, testCase := range cases {
        _, pathErr := NewFileStorage(filepath.Join(t.TempDir(), "sessions.json"), testCase.config)
        _, handleErr := NewFileStorageOverFile(os.Stdout, testCase.config)

        for _, storageErr := range []error{pathErr, handleErr} {
            if nil == storageErr {
                t.Fatalf("expected %s %s refused", testCase.field, testCase.value)
            }

            context := exception.LogContext(storageErr, exception.LogContextOptions{})
            if testCase.field != context["field"] || testCase.value != context["value"] {
                t.Fatalf("expected the refusal to name %s and %s, got %v", testCase.field, testCase.value, context)
            }
        }
    }
}

func TestFileStorage_SaveRecreatesARemovedDirectoryAtTheConfiguredMode(t *testing.T) {
    withZeroUmask(t)

    directory := filepath.Join(t.TempDir(), "nested")
    path := filepath.Join(directory, "sessions.json")

    storage, storageErr := NewFileStorage(path, FileStorageConfig{JournalDisabled: true, DirectoryMode: 0o750})
    if nil != storageErr {
        t.Fatalf("unexpected construction error: %s", storageErr.Error())
    }
    defer func() { _ = storage.CloseWithContext(context.Background()) }()

    if removeErr := os.RemoveAll(directory); nil != removeErr {
        t.Fatalf("unexpected remove error: %s", removeErr.Error())
    }

    if saveErr := storage.Save(sessionRuntimeUnder(context.Background()), "abc", map[string]any{"k": "v"}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("unexpected save error: %s", saveErr.Error())
    }

    requirePermission(t, directory, 0o750)
}

func TestNewFileStorage_LeavesANeighbouringStoragesTemporaryFiles(t *testing.T) {
    directory := t.TempDir()
    path := filepath.Join(directory, "session")

    neighbourPaths := []string{
        filepath.Join(directory, "session.json.123456.tmp"),
        filepath.Join(directory, "session.backup.tmp"),
    }
    for _, neighbourPath := range neighbourPaths {
        if writeErr := os.WriteFile(neighbourPath, []byte("{}"), 0600); nil != writeErr {
            t.Fatalf("could not plant %s: %v", filepath.Base(neighbourPath), writeErr)
        }
    }

    storage, storageErr := NewFileStorage(path, FileStorageConfig{})
    if nil != storageErr {
        t.Fatalf("unexpected construction error: %v", storageErr)
    }
    defer func() {
        _ = storage.CloseWithContext(context.Background())
    }()

    for _, neighbourPath := range neighbourPaths {
        if _, statErr := os.Stat(neighbourPath); nil != statErr {
            t.Fatalf("%s, a temporary file of another name's shape, was swept: %v", filepath.Base(neighbourPath), statErr)
        }
    }
}

func TestFileStorage_TheAccountIndexSurvivesAReopenAndAReplay(t *testing.T) {
    path := filepath.Join(t.TempDir(), "sessions.json")
    frozenClock := conformanceClock()

    journaled := newJournalStorage(t, path, FileStorageConfig{Clock: frozenClock})
    mustStore(t, journaled, "first", time.Hour)
    mustAdmit(t, journaled, "first", "account", bound.Of(3))
    mustStore(t, journaled, "second", time.Hour)
    mustAdmit(t, journaled, "second", "account", bound.Of(3))

    abandonFileStorage(journaled)
    replayed := newJournalStorage(t, path, FileStorageConfig{Clock: frozenClock})
    mustStore(t, replayed, "third", time.Hour)

    if evictedIds := mustAdmit(t, replayed, "third", "account", bound.Of(2)); 1 != len(evictedIds) || "first" != evictedIds[0] {
        t.Fatalf("expected the replayed index to hold the first admission, got %v", evictedIds)
    }

    if closeErr := replayed.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    reopened := newJournalStorage(t, path, FileStorageConfig{Clock: frozenClock})
    defer reopened.CloseWithContext(context.Background())

    mustStore(t, reopened, "fourth", time.Hour)

    if evictedIds := mustAdmit(t, reopened, "fourth", "account", bound.Of(2)); 1 != len(evictedIds) || "second" != evictedIds[0] {
        t.Fatalf("expected the reopened index to keep the order, got %v", evictedIds)
    }
}

func TestFileStorage_AV3SnapshotOpensWithNoAccounts(t *testing.T) {
    path := filepath.Join(t.TempDir(), "sessions.json")
    if writeErr := os.WriteFile(path, []byte(`{"legacy":{"data":{"userId":"u-1"},"expiresAt":0}}`), 0o600); nil != writeErr {
        t.Fatalf("unexpected write error: %v", writeErr)
    }

    storage := newJournalStorage(t, path, FileStorageConfig{Clock: conformanceClock()})
    defer storage.CloseWithContext(context.Background())

    if "" != storage.sessionById["legacy"].Account {
        t.Fatalf("expected no account on a third-major entry, got %q", storage.sessionById["legacy"].Account)
    }

    mustStore(t, storage, "signed-in", time.Hour)

    if evictedIds := mustAdmit(t, storage, "signed-in", "u-1", bound.Of(1)); 0 != len(evictedIds) {
        t.Fatalf("expected the third-major session counted under no account, got %v", evictedIds)
    }
}

func fileStorageOverAClosedHandleWithAdmittedSessions(t *testing.T) (*FileStorage, *clock.FrozenClock) {
    t.Helper()

    fileInstance, createErr := os.CreateTemp(t.TempDir(), "melody_session_admission_rollback_*.json")
    if nil != createErr {
        t.Fatalf("unexpected create temp error: %v", createErr)
    }

    frozenClock := conformanceClock()

    storage, storageErr := NewFileStorageOverFile(fileInstance, FileStorageConfig{Clock: frozenClock})
    if nil != storageErr {
        t.Fatalf("unexpected storage error: %v", storageErr)
    }

    for _, sessionId := range []string{"first", "second", "third"} {
        mustStore(t, storage, sessionId, time.Hour)
    }

    mustAdmit(t, storage, "first", "account", bound.Of(3))
    mustAdmit(t, storage, "second", "account", bound.Of(3))

    if closeErr := fileInstance.Close(); nil != closeErr {
        t.Fatalf("unexpected error closing the handle: %v", closeErr)
    }

    return storage, frozenClock
}

func TestFileStorage_Touch_RestoresTheExpiryWhenTheFlushFails(t *testing.T) {
    storage, frozenClock := fileStorageOverAClosedHandleWithAdmittedSessions(t)

    frozenClock.Advance(40 * time.Minute)
    previousExpiresAt := storage.sessionById["first"].ExpiresAt

    if touched, touchErr := storage.Touch(sessionRuntime(), "first", bound.Of(time.Hour), sessioncontract.TouchOptions{Interval: bound.Of(10 * time.Minute)}); nil == touchErr || true == touched {
        t.Fatalf("expected the failed flush reported, got %t %v", touched, touchErr)
    }

    if previousExpiresAt != storage.sessionById["first"].ExpiresAt {
        t.Fatalf("expected the expiry restored, got %d for %d", storage.sessionById["first"].ExpiresAt, previousExpiresAt)
    }
}

func TestFileStorage_Admit_RestoresTheEntryTheOrderAndTheEvictedWhenTheFlushFails(t *testing.T) {
    storage, _ := fileStorageOverAClosedHandleWithAdmittedSessions(t)

    previousLastAdmittedAt := storage.lastAdmittedAt

    if admission, admitErr := storage.Admit(sessionRuntime(), "third", "account", sessioncontract.AdmitOptions{Limit: bound.Of(2)}); nil == admitErr || 0 != admission.EvictedCount || 0 != len(admission.EvictedIds) {
        t.Fatalf("expected the failed flush reported with nothing evicted, got %v %v", admission, admitErr)
    }

    if "" != storage.sessionById["third"].Account || previousLastAdmittedAt != storage.lastAdmittedAt {
        t.Fatalf("expected the admission rolled back, got %+v and %d", storage.sessionById["third"], storage.lastAdmittedAt)
    }

    if _, restored := storage.sessionById["first"]; false == restored {
        t.Fatal("expected the session the failed admission would have evicted restored")
    }

    requireFileAccountIndexMirrorsEntries(t, storage)
}

func requireFileAccountIndexMirrorsEntries(t *testing.T, storage *FileStorage) {
    t.Helper()

    expected := map[string]map[string]struct{}{}
    for sessionId, entry := range storage.sessionById {
        if "" == entry.Account {
            continue
        }

        if _, exists := expected[entry.Account]; false == exists {
            expected[entry.Account] = map[string]struct{}{}
        }

        expected[entry.Account][sessionId] = struct{}{}
    }

    if false == reflect.DeepEqual(expected, storage.idsByAccount) {
        t.Fatalf("expected the account index %v, got %v", expected, storage.idsByAccount)
    }
}

func TestFileStorage_Admit_AStorageOverAFileIndexesTheSessionsItReads(t *testing.T) {
    frozenClock := conformanceClock()
    path := filepath.Join(t.TempDir(), "sessions.json")

    storage, storageErr := NewFileStorage(path, FileStorageConfig{Clock: frozenClock, JournalDisabled: true})
    if nil != storageErr {
        t.Fatalf("unexpected storage error: %v", storageErr)
    }

    if saveErr := storage.Save(sessionRuntime(), "held", map[string]any{"k": "v"}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    if _, admitErr := storage.Admit(sessionRuntime(), "held", "account", sessioncontract.AdmitOptions{Limit: bound.Of(1)}); nil != admitErr {
        t.Fatalf("unexpected admit error: %v", admitErr)
    }

    if closeErr := storage.CloseWithContext(t.Context()); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    fileInstance, openErr := os.OpenFile(path, os.O_RDWR, 0o600)
    if nil != openErr {
        t.Fatalf("unexpected open error: %v", openErr)
    }
    defer fileInstance.Close()

    overFile, overFileErr := NewFileStorageOverFile(fileInstance, FileStorageConfig{Clock: frozenClock})
    if nil != overFileErr {
        t.Fatalf("unexpected storage error: %v", overFileErr)
    }

    requireFileAccountIndexMirrorsEntries(t, overFile)

    if 1 != len(overFile.idsByAccount["account"]) {
        t.Fatalf("expected the session read from the file indexed, got %v", overFile.idsByAccount)
    }
}

func TestFileStorage_Admit_TheAccountIndexFollowsEveryWriteAndTheReopen(t *testing.T) {
    frozenClock := conformanceClock()
    path := filepath.Join(t.TempDir(), "sessions.json")

    storage, storageErr := NewFileStorage(path, FileStorageConfig{Clock: frozenClock})
    if nil != storageErr {
        t.Fatalf("unexpected storage error: %v", storageErr)
    }

    for index, account := range []string{"a", "a", "a", "b", "b"} {
        sessionId := fmt.Sprintf("%s-%d", account, index)
        if saveErr := storage.Save(sessionRuntime(), sessionId, map[string]any{"k": index}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
            t.Fatalf("unexpected save error: %v", saveErr)
        }

        if _, admitErr := storage.Admit(sessionRuntime(), sessionId, account, sessioncontract.AdmitOptions{Limit: bound.Of(2)}); nil != admitErr {
            t.Fatalf("unexpected admit error: %v", admitErr)
        }

        requireFileAccountIndexMirrorsEntries(t, storage)
    }

    if 2 != len(storage.idsByAccount["a"]) || 2 != len(storage.idsByAccount["b"]) {
        t.Fatalf("expected two sessions held per account, got %v", storage.idsByAccount)
    }

    if _, moveErr := storage.Admit(sessionRuntime(), "b-4", "a", sessioncontract.AdmitOptions{Limit: bound.Of(5)}); nil != moveErr {
        t.Fatalf("unexpected admit error: %v", moveErr)
    }

    requireFileAccountIndexMirrorsEntries(t, storage)

    if deleteErr := storage.Delete(sessionRuntime(), "a-2", sessioncontract.DeleteOptions{}); nil != deleteErr {
        t.Fatalf("unexpected delete error: %v", deleteErr)
    }

    requireFileAccountIndexMirrorsEntries(t, storage)

    if closeErr := storage.CloseWithContext(t.Context()); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    reopened, reopenErr := NewFileStorage(path, FileStorageConfig{Clock: frozenClock})
    if nil != reopenErr {
        t.Fatalf("unexpected reopen error: %v", reopenErr)
    }
    defer reopened.CloseWithContext(context.Background())

    if 0 == len(reopened.idsByAccount) {
        t.Fatal("expected the reopened storage to index its held sessions")
    }

    requireFileAccountIndexMirrorsEntries(t, reopened)
}

func TestFileStorage_AFailedSnapshotReplaceIsAnInfrastructureFailure(t *testing.T) {
    path := filepath.Join(t.TempDir(), "sessions.json")

    storage, storageErr := NewFileStorage(path, FileStorageConfig{JournalDisabled: true})
    if nil != storageErr {
        t.Fatalf("unexpected storage error: %v", storageErr)
    }
    defer storage.CloseWithContext(context.Background())

    if removeErr := os.Remove(path); nil != removeErr && false == os.IsNotExist(removeErr) {
        t.Fatalf("unexpected remove error: %v", removeErr)
    }

    if mkdirErr := os.MkdirAll(filepath.Join(path, "occupied"), 0o700); nil != mkdirErr {
        t.Fatalf("unexpected mkdir error: %v", mkdirErr)
    }

    saveErr := storage.Save(sessionRuntime(), "refused", map[string]any{"k": "v"}, bound.Of(time.Hour), sessioncontract.SaveOptions{})
    if nil == saveErr || false == exception.IsInfrastructureFailure(saveErr) {
        t.Fatalf("expected the failed snapshot replace marked as an infrastructure failure, got %v", saveErr)
    }
}

func TestFileStorage_AFullStorageAnswersErrStorageFullMarked(t *testing.T) {
    storage, storageErr := NewFileStorage(filepath.Join(t.TempDir(), "sessions.json"), FileStorageConfig{MaxSessions: bound.Of(1)})
    if nil != storageErr {
        t.Fatalf("unexpected storage error: %v", storageErr)
    }
    defer storage.CloseWithContext(context.Background())

    if saveErr := storage.Save(sessionRuntime(), "first", map[string]any{}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    saveErr := storage.Save(sessionRuntime(), "second", map[string]any{}, bound.Of(time.Hour), sessioncontract.SaveOptions{})
    if false == exception.ChainIs(saveErr, ErrStorageFull) || false == exception.IsInfrastructureFailure(saveErr) {
        t.Fatalf("expected ErrStorageFull marked as an infrastructure failure, got %v", saveErr)
    }
}

func TestFileStorage_AFlushStepFailingAfterTheDocumentIsAnInfrastructureFailure(t *testing.T) {
    flushErr := persistedDespiteFlushFailure("failed to sync session storage file", nil, errors.New("the disk did not answer"))
    if false == exception.IsInfrastructureFailure(flushErr) || false == exception.ChainIs(flushErr, errSessionStoragePersistedDespiteFlushFailure) {
        t.Fatalf("expected the flush failure marked and naming the persisted document, got %v", flushErr)
    }
}

func TestFileStorage_AFailedInPlaceWriteIsAnInfrastructureFailure(t *testing.T) {
    path := filepath.Join(t.TempDir(), "sessions.json")
    if writeErr := os.WriteFile(path, []byte("{}"), 0o600); nil != writeErr {
        t.Fatalf("unexpected write error: %v", writeErr)
    }

    readOnly, openErr := os.Open(path)
    if nil != openErr {
        t.Fatalf("unexpected open error: %v", openErr)
    }
    defer readOnly.Close()

    inPlaceErr := writeSessionFileInPlace(readOnly, map[string]fileSessionEntry{})
    if nil == inPlaceErr || false == exception.IsInfrastructureFailure(inPlaceErr) {
        t.Fatalf("expected the failed in-place write marked as an infrastructure failure, got %v", inPlaceErr)
    }
}

func TestFileStorage_AValueNestedPastTheSnapshotsDepthIsRefusedAtItsSave(t *testing.T) {
    /* a value of its own nests up to 9,998 levels in an entry, two fewer in the snapshot */
    for depth, isKept := range map[int]bool{9_996: true, 9_997: false, 9_998: false} {
        path := filepath.Join(t.TempDir(), "session.json")
        storage := newJournalStorage(t, path, FileStorageConfig{})

        var nested any
        if decodeErr := json.Unmarshal([]byte(strings.Repeat("[", depth)+strings.Repeat("]", depth)), &nested); nil != decodeErr {
            t.Fatalf("depth %d: unexpected decode error: %v", depth, decodeErr)
        }

        saveErr := storage.Save(sessionRuntime(), "nested", map[string]any{"value": nested}, bound.Of(time.Hour), sessioncontract.SaveOptions{})
        if isKept != (nil == saveErr) {
            t.Fatalf("depth %d: expected kept %v, got %v", depth, isKept, saveErr)
        }

        if closeErr := storage.CloseWithContext(context.Background()); nil != closeErr {
            t.Fatalf("depth %d: unexpected close error: %v", depth, closeErr)
        }

        reopened, reopenErr := NewFileStorage(path, FileStorageConfig{})
        if nil != reopenErr {
            t.Fatalf("depth %d: unexpected reopen error: %v", depth, reopenErr)
        }
        _ = reopened.CloseWithContext(context.Background())
    }
}

func TestFileStorage_ANumberTooLargeToBeReadBackIsRefusedAtItsSave(t *testing.T) {
    for form, journalDisabled := range map[string]bool{"journal": false, "snapshot": true} {
        for number, isKept := range map[json.Number]bool{"1": true, "1e308": true, "1e999": false, "-1e999": false} {
            t.Run(form+" "+number.String(), func(t *testing.T) {
                path := filepath.Join(t.TempDir(), "session.json")
                config := FileStorageConfig{JournalDisabled: journalDisabled}
                storage, storageErr := NewFileStorage(path, config)
                if nil != storageErr {
                    t.Fatalf("unexpected storage error: %v", storageErr)
                }

                if saveErr := storage.Save(sessionRuntime(), "kept", map[string]any{"user": "a"}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
                    t.Fatalf("unexpected save error: %v", saveErr)
                }

                saveErr := storage.Save(sessionRuntime(), "number", map[string]any{"value": []any{number}}, bound.Of(time.Hour), sessioncontract.SaveOptions{})
                if isKept != (nil == saveErr) {
                    t.Fatalf("expected kept %v, got %v", isKept, saveErr)
                }

                if closeErr := storage.CloseWithContext(context.Background()); nil != closeErr {
                    t.Fatalf("unexpected close error: %v", closeErr)
                }

                reopened, reopenErr := NewFileStorage(path, config)
                if nil != reopenErr {
                    t.Fatalf("unexpected reopen error: %v", reopenErr)
                }
                defer reopened.CloseWithContext(context.Background())

                if loaded, loadErr := reopened.Load(sessionRuntime(), "kept", sessioncontract.LoadOptions{}); nil != loadErr || "a" != loaded.Values["user"] {
                    t.Fatalf("expected the other session kept, got %v %v", loaded, loadErr)
                }
            })
        }
    }
}

func TestFileStorage_AValueThatDoesNotEncodeFailsAlikeUnderEveryBound(t *testing.T) {
    messages := map[string]string{}
    for name, maxValueBytes := range map[string]bound.Count{"default": {}, "unlimited": bound.UnlimitedCount()} {
        for form, journalDisabled := range map[string]bool{"journal": false, "snapshot": true} {
            storage, storageErr := NewFileStorage(filepath.Join(t.TempDir(), "sessions.json"), FileStorageConfig{MaxValueBytes: maxValueBytes, JournalDisabled: journalDisabled})
            if nil != storageErr {
                t.Fatalf("unexpected storage error: %v", storageErr)
            }

            saveErr := storage.Save(sessionRuntime(), "unencodable", map[string]any{"channel": make(chan int)}, bound.Of(time.Hour), sessioncontract.SaveOptions{})
            refusal, isRefusal := saveErr.(*exception.Error)
            if false == isRefusal {
                t.Fatalf("%s %s: expected a refusal, got %v", name, form, saveErr)
            }

            messages[name+" "+form] = refusal.Message()
        }
    }

    for key, message := range messages {
        if "failed to encode the session values" != message {
            t.Fatalf("expected every bound and form to fail alike, %s answered %q (%v)", key, message, messages)
        }
    }
}

func TestFileStorage_AShortenedEntryIsSweptAtTheCeilingOnceItLapses(t *testing.T) {
    frozenClock := clock.NewFrozenClock(time.Unix(1_000_000, 0))
    storage, storageErr := NewFileStorage(filepath.Join(t.TempDir(), "sessions.json"), FileStorageConfig{MaxSessions: bound.Of(1), Clock: frozenClock})
    if nil != storageErr {
        t.Fatalf("unexpected storage error: %v", storageErr)
    }
    defer storage.CloseWithContext(context.Background())

    if saveErr := storage.Save(sessionRuntime(), "shortened", map[string]any{"k": "v"}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    if shortened, shortenErr := storage.Shorten(sessionRuntime(), "shortened", bound.Of(time.Minute), sessioncontract.ShortenOptions{}); nil != shortenErr || false == shortened {
        t.Fatalf("expected the entry shortened, got %t %v", shortened, shortenErr)
    }

    frozenClock.Advance(2 * time.Minute)

    if saveErr := storage.Save(sessionRuntime(), "visitor", map[string]any{"k": "v"}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("expected the lapsed shortened entry swept for the visitor, got %v", saveErr)
    }
}

func TestFileStorage_ASecondStorageOnAPathAnotherHoldsIsRefusedUntilTheFirstCloses(t *testing.T) {
    path := filepath.Join(t.TempDir(), "sessions.json")

    first, firstErr := NewFileStorage(path, FileStorageConfig{})
    if nil != firstErr {
        t.Fatalf("unexpected storage error: %v", firstErr)
    }

    startedAt := time.Now()
    second, secondErr := NewFileStorage(path, FileStorageConfig{LockWaitTimeout: bound.Of(time.Duration(0))})
    if nil != second || false == errors.Is(secondErr, ErrFileStorageLocked) {
        t.Fatalf("expected the second storage refused with ErrFileStorageLocked, got %v", secondErr)
    }

    if elapsed := time.Since(startedAt); elapsed > time.Second {
        t.Fatalf("expected the zero wait to refuse at once, it took %s", elapsed)
    }

    if closeErr := first.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    reopened, reopenErr := NewFileStorage(path, FileStorageConfig{})
    if nil != reopenErr {
        t.Fatalf("expected the path free once the first storage closed, got %v", reopenErr)
    }
    _ = reopened.CloseWithContext(context.Background())
}

func TestFileStorage_APathReachedThroughASymlinkTakesTheSameLock(t *testing.T) {
    directory := t.TempDir()
    realPath := filepath.Join(directory, "sessions.json")

    first, firstErr := NewFileStorage(realPath, FileStorageConfig{})
    if nil != firstErr {
        t.Fatalf("unexpected storage error: %v", firstErr)
    }
    defer func() {
        _ = first.CloseWithContext(context.Background())
    }()

    if saveErr := first.Save(sessionRuntime(), "visitor", map[string]any{"k": "v"}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    aliasPath := filepath.Join(directory, "alias.json")
    if linkErr := os.Symlink(realPath, aliasPath); nil != linkErr {
        t.Skipf("no symlink here: %v", linkErr)
    }

    second, secondErr := NewFileStorage(aliasPath, FileStorageConfig{LockWaitTimeout: bound.Of(time.Duration(0))})
    if nil != second || false == errors.Is(secondErr, ErrFileStorageLocked) {
        if nil != second {
            _ = second.CloseWithContext(context.Background())
        }

        t.Fatalf("expected the storage reached through the symlink refused with ErrFileStorageLocked, got %v", secondErr)
    }
}

func TestFileStorage_ASecondStorageWaitsForAHolderThatReleasesWithinLockWaitTimeout(t *testing.T) {
    path := filepath.Join(t.TempDir(), "sessions.json")

    first, firstErr := NewFileStorage(path, FileStorageConfig{})
    if nil != firstErr {
        t.Fatalf("unexpected storage error: %v", firstErr)
    }

    if saveErr := first.Save(sessionRuntime(), "visitor", map[string]any{"k": "v"}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    const holdFor = 150 * time.Millisecond
    released := make(chan error, 1)
    go func() {
        time.Sleep(holdFor)
        released <- first.CloseWithContext(context.Background())
    }()

    startedAt := time.Now()
    second, secondErr := NewFileStorage(path, FileStorageConfig{LockWaitTimeout: bound.Of(5 * time.Second)})
    elapsed := time.Since(startedAt)
    if closeErr := <-released; nil != closeErr {
        t.Fatalf("unexpected close error: %v", closeErr)
    }

    if nil != secondErr {
        t.Fatalf("expected the second storage in once the first released the path, got %v", secondErr)
    }
    defer func() {
        _ = second.CloseWithContext(context.Background())
    }()

    if elapsed < holdFor/2 {
        t.Fatalf("expected the second storage to wait for the holder, it answered after %s", elapsed)
    }

    if loadResult, loadErr := second.Load(sessionRuntime(), "visitor", sessioncontract.LoadOptions{}); nil != loadErr || false == loadResult.Found {
        t.Fatalf("expected the second storage to read what the first wrote, got %t %v", loadResult.Found, loadErr)
    }
}

func TestFileStorage_AHolderPastLockWaitTimeoutRefusesNamingTheField(t *testing.T) {
    path := filepath.Join(t.TempDir(), "sessions.json")

    first, firstErr := NewFileStorage(path, FileStorageConfig{})
    if nil != firstErr {
        t.Fatalf("unexpected storage error: %v", firstErr)
    }
    defer func() {
        _ = first.CloseWithContext(context.Background())
    }()

    const wait = 200 * time.Millisecond
    startedAt := time.Now()
    second, secondErr := NewFileStorage(path, FileStorageConfig{LockWaitTimeout: bound.Of(wait)})
    elapsed := time.Since(startedAt)

    var refusal *exception.Error
    if nil != second || false == errors.Is(secondErr, ErrFileStorageLocked) || false == errors.As(secondErr, &refusal) || "FileStorageConfig.LockWaitTimeout" != refusal.Context()["field"] {
        t.Fatalf("expected the second storage refused with ErrFileStorageLocked naming FileStorageConfig.LockWaitTimeout, got %v", secondErr)
    }

    if elapsed < wait {
        t.Fatalf("expected the refusal after the wait of %s, it came after %s", wait, elapsed)
    }
}

func TestNewFileStorage_RefusesAnUnlimitedLockWaitTimeout(t *testing.T) {
    storage, storageErr := NewFileStorage(filepath.Join(t.TempDir(), "sessions.json"), FileStorageConfig{LockWaitTimeout: bound.UnlimitedDuration()})
    var refusal *exception.Error
    if nil != storage || false == errors.As(storageErr, &refusal) || "FileStorageConfig.LockWaitTimeout" != refusal.Context()["field"] {
        t.Fatalf("expected an unlimited wait refused naming the field, got %v", storageErr)
    }
}

const thirdMajorSessionSnapshot = `{"session-a":{"data":{"cart":"three items"},"expiresAt":0}}` + "\n"

func TestFileStorage_ReadsAThirdMajorSnapshotWarnsAndWritesItBackMarked(t *testing.T) {
    t.Cleanup(legacyv3.ForgetLegacyReadWarnings)

    path := filepath.Join(t.TempDir(), "session.json")
    if writeErr := os.WriteFile(path, []byte(thirdMajorSessionSnapshot), 0o600); nil != writeErr {
        t.Fatalf("write: %v", writeErr)
    }

    /* an earlier read in the process spends the warning of the kind for a minute */
    earlier, earlierErr := NewFileStorage(path, FileStorageConfig{Logger: &recordingJournalLogger{}, JournalDisabled: true})
    if nil != earlierErr {
        t.Fatalf("unexpected construction error: %v", earlierErr)
    }
    _ = earlier.CloseWithContext(context.Background())
    if writeErr := os.WriteFile(path, []byte(thirdMajorSessionSnapshot), 0o600); nil != writeErr {
        t.Fatalf("write: %v", writeErr)
    }
    legacyv3.ForgetLegacyReadWarnings()

    logger := &recordingJournalLogger{}
    storage, storageErr := NewFileStorage(path, FileStorageConfig{Logger: logger, JournalDisabled: true})
    if nil != storageErr {
        t.Fatalf("unexpected construction error: %v", storageErr)
    }
    t.Cleanup(func() { _ = storage.CloseWithContext(context.Background()) })

    if constructed, _ := os.ReadFile(path); false == strings.HasPrefix(string(constructed), `{"_melody":4,"sessions":{`) {
        t.Fatalf("expected the snapshot rewritten marked at construction, got %s", constructed)
    }

    loadResult, loadErr := storage.Load(sessionRuntime(), "session-a", sessioncontract.LoadOptions{})
    exists := loadResult.Found
    data := loadResult.Values
    if nil != loadErr || false == exists || "three items" != data["cart"] {
        t.Fatalf("expected the third major's session read, got %v %t %v", data, exists, loadErr)
    }

    warned := false
    for _, record := range logger.records {
        if "warning" == record.level && serializercontract.LegacyFormatReadWarningMessage == record.message && string(legacyv3.PayloadKindSessionSnapshot) == record.context["kind"] {
            warned = true
        }
    }
    if false == warned {
        t.Fatalf("expected the legacy read warning on the storage's logger, got %+v", logger.records)
    }

    if saveErr := storage.Save(sessionRuntime(), "session-b", map[string]any{"k": "v"}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    content, readErr := os.ReadFile(path)
    if nil != readErr || false == strings.HasPrefix(string(content), `{"_melody":4,"sessions":{`) || false == strings.Contains(string(content), `"session-a"`) {
        t.Fatalf("expected the snapshot written back marked, every session kept, got %s %v", content, readErr)
    }
}

func TestFileStorage_RefusesAThirdMajorSnapshotWhenOnlyTheCurrentFormatIsSupported(t *testing.T) {
    path := filepath.Join(t.TempDir(), "session.json")
    if writeErr := os.WriteFile(path, []byte(thirdMajorSessionSnapshot), 0o600); nil != writeErr {
        t.Fatalf("write: %v", writeErr)
    }

    _, storageErr := NewFileStorage(path, FileStorageConfig{SupportedFormatVersions: []serializercontract.FormatVersion{serializercontract.FormatVersion4}})
    if false == errors.Is(storageErr, serializercontract.ErrFormatVersionRefused) {
        t.Fatalf("expected the third major's snapshot refused, got %v", storageErr)
    }

    content, _ := os.ReadFile(path)
    if thirdMajorSessionSnapshot != string(content) {
        t.Fatalf("expected the refused snapshot left as it was, got %s", content)
    }
}

func TestFileStorage_AMarkedSnapshotReadsNoKeySpelledInAnotherCase(t *testing.T) {
    path := filepath.Join(t.TempDir(), "session.json")
    snapshot := `{"_melody":4,"Sessions":{"intruder":{"data":{},"expiresAt":0}},"sessions":{"kept":{"data":{"k":"v"},"ExpiresAt":1}}}`
    if writeErr := os.WriteFile(path, []byte(snapshot), 0o600); nil != writeErr {
        t.Fatalf("write: %v", writeErr)
    }

    storage, storageErr := NewFileStorage(path, FileStorageConfig{JournalDisabled: true})
    if nil != storageErr {
        t.Fatalf("unexpected construction error: %v", storageErr)
    }
    t.Cleanup(func() { _ = storage.CloseWithContext(context.Background()) })

    if loadResult, _ := storage.Load(sessionRuntime(), "intruder", sessioncontract.LoadOptions{}); true == loadResult.Found {
        t.Fatalf("expected the sessions under another case left out")
    }

    if loadResult, _ := storage.Load(sessionRuntime(), "kept", sessioncontract.LoadOptions{}); false == loadResult.Found {
        t.Fatalf("expected the session under the exact key read, its expiry spelled in another case left out so it never expires")
    }
}

func TestFileStorage_RefusesASupportedFormatVersionWithoutATranslatorNamingTheField(t *testing.T) {
    _, storageErr := NewFileStorage(filepath.Join(t.TempDir(), "session.json"), FileStorageConfig{SupportedFormatVersions: []serializercontract.FormatVersion{2}})
    if nil == storageErr || false == strings.Contains(storageErr.Error(), "supported format versions") {
        t.Fatalf("expected the version refused, got %v", storageErr)
    }
}

func TestFileStorage_AMarkedSnapshotWithoutItsSessionsIsRefused(t *testing.T) {
    for _, snapshot := range []string{`{"_melody":4}`, `{"_melody":4,"sessions":null}`} {
        path := filepath.Join(t.TempDir(), "session.json")
        if writeErr := os.WriteFile(path, []byte(snapshot), 0o600); nil != writeErr {
            t.Fatalf("write: %v", writeErr)
        }

        if _, storageErr := NewFileStorage(path, FileStorageConfig{JournalDisabled: true}); nil == storageErr {
            t.Fatalf("%s: expected the snapshot refused", snapshot)
        }
    }
}

func TestFileStorage_OverAHandleWritesTheSnapshotMarked(t *testing.T) {
    path := filepath.Join(t.TempDir(), "session.json")
    fileInstance, openErr := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
    if nil != openErr {
        t.Fatalf("open: %v", openErr)
    }
    t.Cleanup(func() { _ = fileInstance.Close() })

    storage, storageErr := NewFileStorageOverFile(fileInstance, FileStorageConfig{})
    if nil != storageErr {
        t.Fatalf("unexpected construction error: %v", storageErr)
    }

    if saveErr := storage.Save(sessionRuntime(), "abc", map[string]any{"k": "v"}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    content, _ := os.ReadFile(path)
    if false == strings.HasPrefix(string(content), `{"_melody":4,"sessions":{"abc":`) {
        t.Fatalf("expected the in-place snapshot marked, got %s", content)
    }
}

func TestFileStorage_OverAHandleRefusesAThirdMajorSnapshotWhenOnlyTheCurrentFormatIsSupported(t *testing.T) {
    path := filepath.Join(t.TempDir(), "session.json")
    if writeErr := os.WriteFile(path, []byte(thirdMajorSessionSnapshot), 0o600); nil != writeErr {
        t.Fatalf("write: %v", writeErr)
    }

    fileInstance, openErr := os.OpenFile(path, os.O_RDWR, 0o600)
    if nil != openErr {
        t.Fatalf("open: %v", openErr)
    }
    t.Cleanup(func() { _ = fileInstance.Close() })

    _, storageErr := NewFileStorageOverFile(fileInstance, FileStorageConfig{SupportedFormatVersions: []serializercontract.FormatVersion{serializercontract.FormatVersion4}})
    if false == errors.Is(storageErr, serializercontract.ErrFormatVersionRefused) {
        t.Fatalf("expected the third major's snapshot refused over a handle, got %v", storageErr)
    }
}

func TestFileStorage_RewritesAThirdMajorSnapshotMarkedAtConstructionWithTheJournalOn(t *testing.T) {
    path := filepath.Join(t.TempDir(), "session.json")
    if writeErr := os.WriteFile(path, []byte(thirdMajorSessionSnapshot), 0o600); nil != writeErr {
        t.Fatalf("write: %v", writeErr)
    }

    storage, storageErr := NewFileStorage(path, FileStorageConfig{Logger: &recordingJournalLogger{}})
    if nil != storageErr {
        t.Fatalf("unexpected construction error: %v", storageErr)
    }
    t.Cleanup(func() { _ = storage.CloseWithContext(context.Background()) })

    content, _ := os.ReadFile(path)
    if false == strings.HasPrefix(string(content), `{"_melody":4,"sessions":{"session-a":`) {
        t.Fatalf("expected the snapshot rewritten marked at construction, got %s", content)
    }

    journal, _ := os.ReadFile(sessionJournalPath(path))
    if false == strings.Contains(string(journal), digestOf(content)) {
        t.Fatalf("expected the journal to extend the rewritten snapshot, got %s", journal)
    }
}

func TestFileStorage_OverAHandleRewritesAThirdMajorSnapshotMarkedAtConstruction(t *testing.T) {
    path := filepath.Join(t.TempDir(), "session.json")
    if writeErr := os.WriteFile(path, []byte(thirdMajorSessionSnapshot), 0o600); nil != writeErr {
        t.Fatalf("write: %v", writeErr)
    }

    fileInstance, openErr := os.OpenFile(path, os.O_RDWR, 0o600)
    if nil != openErr {
        t.Fatalf("open: %v", openErr)
    }
    t.Cleanup(func() { _ = fileInstance.Close() })

    if _, storageErr := NewFileStorageOverFile(fileInstance, FileStorageConfig{Logger: &recordingJournalLogger{}}); nil != storageErr {
        t.Fatalf("unexpected construction error: %v", storageErr)
    }

    content, _ := os.ReadFile(path)
    if false == strings.HasPrefix(string(content), `{"_melody":4,"sessions":{"session-a":`) {
        t.Fatalf("expected the snapshot rewritten marked at construction, got %s", content)
    }
}

func TestFileStorage_AMarkedSnapshotIsNotRewrittenAtConstruction(t *testing.T) {
    path := filepath.Join(t.TempDir(), "session.json")
    marked := `{"_melody":4, "sessions":{}}`
    if writeErr := os.WriteFile(path, []byte(marked), 0o600); nil != writeErr {
        t.Fatalf("write: %v", writeErr)
    }

    storage, storageErr := NewFileStorage(path, FileStorageConfig{JournalDisabled: true})
    if nil != storageErr {
        t.Fatalf("unexpected construction error: %v", storageErr)
    }
    t.Cleanup(func() { _ = storage.CloseWithContext(context.Background()) })

    if content, _ := os.ReadFile(path); marked != string(content) {
        t.Fatalf("expected a marked snapshot left as it was, got %s", content)
    }
}
