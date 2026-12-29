package session

import (
    "encoding/json"
    "errors"
    "math"
    "os"
    "path/filepath"
    "strconv"
    "strings"
    "sync"
    "testing"
    "time"

    "github.com/precision-soft/melody/v3/clock"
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

    storage, err := NewFileStorageFromFile(fileInstance)
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }

    closeErr := storage.Close()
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

    storage, err := NewFileStorageFromPath(path)
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }

    saveErr := storage.Save(
        "abc",
        map[string]any{"k": "v"},
        2*time.Second,
    )
    if nil != saveErr {
        t.Fatalf("unexpected save error: %s", saveErr.Error())
    }

    closeErr := storage.Close()
    if nil != closeErr {
        t.Fatalf("unexpected close error: %s", closeErr.Error())
    }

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

    storage1, err := NewFileStorageFromPath(path)
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }

    saveErr := storage1.Save(
        "abc",
        map[string]any{"k": "v"},
        0,
    )
    if nil != saveErr {
        t.Fatalf("unexpected save error: %s", saveErr.Error())
    }

    loadAfterSaveData, loadAfterSaveExists, loadAfterSaveErr := storage1.Load("abc")
    if nil != loadAfterSaveErr {
        t.Fatalf("unexpected load error: %s", loadAfterSaveErr.Error())
    }

    if false == loadAfterSaveExists {
        t.Fatalf("expected session to exist after save")
    }

    if "v" != loadAfterSaveData["k"].(string) {
        t.Fatalf("expected saved value")
    }

    closeErr := storage1.Close()
    if nil != closeErr {
        t.Fatalf("unexpected close error: %s", closeErr.Error())
    }

    storage2, err := NewFileStorageFromPath(path)
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }

    data, exists, loadErr := storage2.Load("abc")
    if nil != loadErr {
        t.Fatalf("unexpected load error: %s", loadErr.Error())
    }

    if false == exists {
        t.Fatalf("expected session to exist after reload")
    }

    if "v" != data["k"].(string) {
        t.Fatalf("expected persisted value")
    }

    _ = storage2.Close()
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

    storage1, err := NewFileStorageFromFile(fileInstance)
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }

    saveErr := storage1.Save(
        "abc",
        map[string]any{"k": "v"},
        0,
    )
    if nil != saveErr {
        t.Fatalf("unexpected save error: %s", saveErr.Error())
    }

    storage2, err := NewFileStorageFromFile(fileInstance)
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }

    data, exists, loadErr := storage2.Load("abc")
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

    storage, err := NewFileStorageFromPath(path)
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }
    defer storage.Close()

    if saveErr := storage.Save("expired", map[string]any{"k": "v"}, time.Hour); nil != saveErr {
        t.Fatalf("unexpected save error: %s", saveErr.Error())
    }

    if saveErr := storage.Save("live", map[string]any{"k": "live"}, time.Hour); nil != saveErr {
        t.Fatalf("unexpected save error: %s", saveErr.Error())
    }

    expireStoredEntry(t, storage, "expired")

    data, exists, loadErr := storage.Load("expired")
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

    liveData, liveExists, liveErr := storage.Load("live")
    if nil != liveErr {
        t.Fatalf("unexpected live load error: %s", liveErr.Error())
    }
    if false == liveExists || "live" != liveData["k"] {
        t.Fatalf("expected the unexpired sibling to survive, got exists=%v data=%v", liveExists, liveData)
    }

    storage2, err := NewFileStorageFromPath(path)
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }
    defer storage2.Close()

    _, existsAfterReload, loadAfterReloadErr := storage2.Load("expired")
    if nil != loadAfterReloadErr {
        t.Fatalf("unexpected reload error: %s", loadAfterReloadErr.Error())
    }

    if true == existsAfterReload {
        t.Fatalf("expected expired entry to be persisted as removed")
    }

    _, liveExistsAfterReload, liveReloadErr := storage2.Load("live")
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

    storage, err := NewFileStorageFromPath(path)
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }
    defer storage.Close()

    if saveErr := storage.Save("lapsed", map[string]any{"k": "v"}, time.Hour); nil != saveErr {
        t.Fatalf("unexpected save error: %s", saveErr.Error())
    }

    if saveErr := storage.Save("keeper", map[string]any{"k": "keeper"}, time.Hour); nil != saveErr {
        t.Fatalf("unexpected save error: %s", saveErr.Error())
    }

    expireStoredEntry(t, storage, "lapsed")

    if saveErr := storage.Save("keeper", map[string]any{"k": "keeper"}, time.Hour); nil != saveErr {
        t.Fatalf("unexpected save error: %s", saveErr.Error())
    }

    if _, stillStored := storage.sessionById["lapsed"]; true == stillStored {
        t.Fatalf("expected the lapsed entry to be purged from the in-memory state")
    }

    reader, err := NewFileStorageFromPath(path)
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }
    defer reader.Close()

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

    storage, err := NewFileStorageFromPath(path)
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }
    defer storage.Close()

    deleteErr := storage.Delete("")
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

    storage, err := NewFileStorageFromPath(path)
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }

    if saveErr := storage.Save("abc", map[string]any{"k": "v"}, time.Hour); nil != saveErr {
        t.Fatalf("unexpected save error: %s", saveErr.Error())
    }

    _ = storage.Close()

    deleteErr := storage.Delete("abc")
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

    storage, err := NewFileStorageFromPath(path)
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }

    if saveErr := storage.Save("deleted", map[string]any{"k": "v"}, time.Hour); nil != saveErr {
        t.Fatalf("unexpected save error: %s", saveErr.Error())
    }

    if saveErr := storage.Save("kept", map[string]any{"k": "kept"}, time.Hour); nil != saveErr {
        t.Fatalf("unexpected save error: %s", saveErr.Error())
    }

    if deleteErr := storage.Delete("deleted"); nil != deleteErr {
        t.Fatalf("unexpected delete error: %s", deleteErr.Error())
    }

    if _, stillStored := storage.sessionById["deleted"]; true == stillStored {
        t.Fatalf("expected the deleted entry to be gone from the in-memory state")
    }

    _, exists, loadErr := storage.Load("deleted")
    if nil != loadErr {
        t.Fatalf("unexpected load error: %s", loadErr.Error())
    }
    if true == exists {
        t.Fatalf("expected the deleted session to be absent")
    }

    _ = storage.Close()

    reader, err := NewFileStorageFromPath(path)
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }
    defer reader.Close()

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

    if deleteErr := unwritableStorage.Delete("never-stored"); nil != deleteErr {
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

    storage, err := NewFileStorageFromFile(fileInstance)
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }

    if saveErr := storage.Save("doomed", map[string]any{"k": "v"}, time.Hour); nil != saveErr {
        t.Fatalf("unexpected save error: %s", saveErr.Error())
    }

    if closeErr := fileInstance.Close(); nil != closeErr {
        t.Fatalf("unexpected error closing the handle: %s", closeErr.Error())
    }

    deleteErr := storage.Delete("doomed")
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

    storage, err := NewFileStorageFromPath(path)
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }

    if err := storage.Close(); nil != err {
        t.Fatalf("unexpected first close error: %s", err.Error())
    }

    if err := storage.Close(); nil != err {
        t.Fatalf("unexpected second close error: %s", err.Error())
    }
}

func TestNewFileStorageFromPath_RefusesAPathWhoseDirectoryCannotBeCreated(t *testing.T) {
    directory := t.TempDir()

    blockingFilePath := filepath.Join(directory, "blocking")
    if writeErr := os.WriteFile(blockingFilePath, []byte("x"), 0644); nil != writeErr {
        t.Fatalf("unexpected error seeding the blocking file: %s", writeErr.Error())
    }

    storage, storageErr := NewFileStorageFromPath(filepath.Join(blockingFilePath, "nested", "session.json"))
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

    storage, err := NewFileStorageFromPath(path)
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }

    if saveErr := storage.Save("abc", map[string]any{"k": "v"}, time.Hour); nil != saveErr {
        t.Fatalf("unexpected save error: %s", saveErr.Error())
    }

    _ = storage.Close()

    _, exists, loadErr := storage.Load("abc")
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

/* calls the reader directly: the constructor above it creates the directory first and would fail ahead of this line */
func TestReadSessionFileAtPath_ReportsAnOpenFailureThatIsNotAMissingFile(t *testing.T) {
    directory := t.TempDir()

    blockingFilePath := filepath.Join(directory, "blocking")
    if writeErr := os.WriteFile(blockingFilePath, []byte("x"), 0644); nil != writeErr {
        t.Fatalf("unexpected error seeding the blocking file: %s", writeErr.Error())
    }

    decoded, readErr := readSessionFileAtPath(filepath.Join(blockingFilePath, "session.json"))
    if nil == readErr {
        t.Fatalf("expected a path under a regular file to be reported")
    }

    if nil != decoded {
        t.Fatalf("expected no decoded snapshot on an open failure")
    }

    if "failed to open session storage file" != readErr.Error() {
        t.Fatalf("expected the open refusal, got %q", readErr.Error())
    }

    empty, missingErr := readSessionFileAtPath(filepath.Join(directory, "never-written.json"))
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

    storage, err := NewFileStorageFromFile(fileInstance)
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }

    storage.file = nil

    saveErr := storage.Save("abc", map[string]any{"k": "v"}, time.Hour)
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

    storage, err := NewFileStorageFromPath(path)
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

    closeErr := storage.Close()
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

    storage, err := NewFileStorageFromPath(path)
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }

    _ = storage.Close()

    saveErr := storage.Save("k", map[string]any{"v": 1}, time.Minute)
    if nil == saveErr {
        t.Fatalf("expected save after close to error")
    }
}

func TestFileStorage_AtomicWrite_DoesNotLeaveTempFiles(t *testing.T) {
    directory := t.TempDir()
    path := filepath.Join(directory, "session.json")

    storage, err := NewFileStorageFromPath(path)
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }
    defer storage.Close()

    for iteration := 0; iteration < 5; iteration++ {
        saveErr := storage.Save(
            "s"+strconv.Itoa(iteration),
            map[string]any{"iteration": iteration},
            time.Minute,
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
        if "session.json" == name {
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
    })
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

    writeErr := writeSessionFileAtomically(filepath.Join(blockingFilePath, "nested", "session.json"), map[string]fileSessionEntry{})
    if nil == writeErr {
        t.Fatalf("expected a directory under a regular file to be refused")
    }

    if "failed to create session storage directory" != writeErr.Error() {
        t.Fatalf("expected the directory refusal, got %q", writeErr.Error())
    }
}

func TestNewFileStorageFromFile_RefusesAHandleThatCannotBeSeeked(t *testing.T) {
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

    storage, storageErr := NewFileStorageFromFile(fileInstance)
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

func TestNewFileStorageFromFile_RefusesAHandleOpenedForAppending(t *testing.T) {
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

    storage, storageErr := NewFileStorageFromFile(fileInstance)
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

func TestNewFileStorageFromPath_RefusesAFileThatIsNotASnapshot(t *testing.T) {
    directory := t.TempDir()
    path := filepath.Join(directory, "session.json")

    if writeErr := os.WriteFile(path, []byte("not json at all"), 0644); nil != writeErr {
        t.Fatalf("unexpected error seeding the storage file: %s", writeErr.Error())
    }

    storage, storageErr := NewFileStorageFromPath(path)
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

func TestNewFileStorageFromPath_RefusesAnEmptyPath(t *testing.T) {
    for _, path := range []string{"", ".", "./"} {
        storage, storageErr := NewFileStorageFromPath(path)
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

func TestNewFileStorageFromFile_RefusesAWriteOnlyHandleAtTheRead(t *testing.T) {
    fileInstance := openSeededSessionFile(t, os.O_WRONLY)

    storage, storageErr := NewFileStorageFromFile(fileInstance)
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

func TestNewFileStorageFromFile_AcceptsAReadWriteHandleAndSaves(t *testing.T) {
    fileInstance := openSeededSessionFile(t, os.O_RDWR)

    storage, storageErr := NewFileStorageFromFile(fileInstance)
    if nil != storageErr {
        t.Fatalf("unexpected error over a read-write handle: %s", storageErr.Error())
    }

    if saveErr := storage.Save("sid-1", map[string]any{"key": "value"}, 0); nil != saveErr {
        t.Fatalf("unexpected save error over a read-write handle: %s", saveErr.Error())
    }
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

func newFileStorageOverAReadOnlyHandle(t *testing.T, path string) *FileStorage {
    t.Helper()

    readWriteHandle, openErr := os.OpenFile(path, os.O_RDWR, 0644)
    if nil != openErr {
        t.Fatalf("unexpected error opening the storage file: %s", openErr.Error())
    }

    storage, storageErr := NewFileStorageFromFile(readWriteHandle)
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

func TestNewFileStorageFromFile_RefusesANilHandle(t *testing.T) {
    storage, storageErr := NewFileStorageFromFile(nil)
    if nil == storageErr {
        t.Fatalf("expected a nil handle to be refused")
    }

    if nil != storage {
        t.Fatalf("expected no storage over a nil handle")
    }

    if "session storage file is nil" != storageErr.Error() {
        t.Fatalf("expected the nil handle refusal, got %q", storageErr.Error())
    }
}

func TestFileStorage_ConcurrentLoadSaveIsRaceFree(t *testing.T) {
    directory := t.TempDir()
    path := filepath.Join(directory, "session.json")

    storage, err := NewFileStorageFromPath(path)
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }
    defer storage.Close()

    sessionId := "concurrent-session"

    if saveErr := storage.Save(sessionId, map[string]any{"counter": 0}, time.Minute); nil != saveErr {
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
                    sessionId,
                    map[string]any{
                        "counter": index,
                        "worker":  strconv.Itoa(writerId),
                        "nested": map[string]any{
                            "value": index,
                        },
                    },
                    time.Minute,
                )
            }
        }(writerIndex)
    }

    for readerIndex := 0; readerIndex < 4; readerIndex++ {
        waitGroup.Add(1)
        go func() {
            defer waitGroup.Done()
            for index := 0; index < iterations; index++ {
                loaded, _, loadErr := storage.Load(sessionId)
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

    storage, err := NewFileStorageFromFile(fileInstance)
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }

    saveErr := storage.Save("keep", map[string]any{"k": "v"}, 0)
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

    badSaveErr := storage.Save("bad", map[string]any{"ch": make(chan int)}, 0)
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

    reader, err := NewFileStorageFromFile(fileInstance)
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }

    data, exists, loadErr := reader.Load("keep")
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

    storage, err := NewFileStorageFromFile(fileInstance)
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }

    if saveErr := storage.Save("existing", map[string]any{"v": "old"}, 0); nil != saveErr {
        t.Fatalf("unexpected save error: %s", saveErr.Error())
    }

    if newErr := storage.Save("fresh", map[string]any{"ch": make(chan int)}, 0); nil == newErr {
        t.Fatalf("expected the non-marshalable save to fail")
    }
    if _, exists, loadErr := storage.Load("fresh"); nil != loadErr {
        t.Fatalf("unexpected load error: %s", loadErr.Error())
    } else if true == exists {
        t.Fatalf("a failed Save of a new id must not be observable via Load")
    }

    if updErr := storage.Save("existing", map[string]any{"ch": make(chan int)}, 0); nil == updErr {
        t.Fatalf("expected the non-marshalable update to fail")
    }
    data, exists, loadErr := storage.Load("existing")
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

    storage, storageErr := NewFileStorageFromFile(characterDevice)
    if nil != storageErr {
        t.Fatalf("unexpected storage error: %s", storageErr.Error())
    }

    saveErr := storage.Save("kept", map[string]any{"v": "new"}, 0)
    if nil == saveErr {
        t.Fatalf("expected the truncation refusal to be reported")
    }

    if false == errors.Is(saveErr, errSessionStoragePersistedDespiteFlushFailure) {
        t.Fatalf("expected the failure to carry the persisted-despite-flush mark, got %s", saveErr.Error())
    }

    data, exists, loadErr := storage.Load("kept")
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

    storage, storageErr := NewFileStorageFromFile(characterDevice)
    if nil != storageErr {
        t.Fatalf("unexpected storage error: %s", storageErr.Error())
    }

    if saveErr := storage.Save("gone", map[string]any{"v": "old"}, 0); false == errors.Is(saveErr, errSessionStoragePersistedDespiteFlushFailure) {
        t.Fatalf("expected the seeding save to fail only past the persist, got %v", saveErr)
    }

    deleteErr := storage.Delete("gone")
    if nil == deleteErr {
        t.Fatalf("expected the truncation refusal to be reported")
    }

    if false == errors.Is(deleteErr, errSessionStoragePersistedDespiteFlushFailure) {
        t.Fatalf("expected the failure to carry the persisted-despite-flush mark, got %s", deleteErr.Error())
    }

    if _, exists, loadErr := storage.Load("gone"); nil != loadErr {
        t.Fatalf("unexpected load error: %s", loadErr.Error())
    } else if true == exists {
        t.Fatalf("expected the entry deleted before the failed flush to stay deleted")
    }
}

func TestFileStorage_Save_TtlBeyondYear2262IsKeptNotPurged(t *testing.T) {
    directory := t.TempDir()
    path := filepath.Join(directory, "session.json")

    storage, err := NewFileStorageFromPath(path)
    if nil != err {
        t.Fatalf("unexpected storage error: %s", err.Error())
    }
    defer storage.Close()

    if saveErr := storage.Save("forever", map[string]any{"k": "v"}, time.Duration(math.MaxInt64)); nil != saveErr {
        t.Fatalf("unexpected save error: %s", saveErr.Error())
    }

    data, exists, loadErr := storage.Load("forever")
    if nil != loadErr {
        t.Fatalf("unexpected load error: %s", loadErr.Error())
    }
    if false == exists {
        t.Fatalf("expected the session saved with a very large ttl to be kept, not purged as already expired")
    }
    if "v" != data["k"].(string) {
        t.Fatalf("expected the persisted session data to survive, got %v", data)
    }

    reader, err := NewFileStorageFromPath(path)
    if nil != err {
        t.Fatalf("unexpected reader storage error: %s", err.Error())
    }
    defer reader.Close()

    reloadData, reloadExists, reloadErr := reader.Load("forever")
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

    storage, newErr := NewFileStorageFromPath(path)
    if nil != newErr {
        t.Fatalf("unexpected storage error: %v", newErr)
    }

    saveErr := storage.Save("expired", map[string]any{"user": "alice"}, time.Hour)
    if nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    saveErr = storage.Save("live", map[string]any{"user": "bob"}, time.Hour)
    if nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    agedEntry := storage.sessionById["expired"]
    agedEntry.ExpiresAt = time.Now().Add(-time.Hour).UnixNano()
    storage.sessionById["expired"] = agedEntry

    _, exists, loadErr := storage.Load("expired")
    if nil != loadErr {
        t.Fatalf("unexpected load error: %v", loadErr)
    }

    if true == exists {
        t.Fatalf("expected the expired session not to be handed back")
    }

    if _, stillThere := storage.sessionById["expired"]; true == stillThere {
        t.Fatalf("expected the expired session to be gone from the map")
    }

    reopened, reopenErr := NewFileStorageFromPath(path)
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

    data, exists, loadErr := storage.Load(sessionId)
    if nil != loadErr {
        t.Fatalf("expected a lapsed entry to answer absent rather than surface the housekeeping failure, got %v", loadErr)
    }

    if true == exists || nil != data {
        t.Fatalf("expected the lapsed entry to be reported absent")
    }

    manager := NewManager(storage, time.Minute)

    if nil != manager.Session(sessionId) {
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

    storage, storageErr := NewFileStorageFromFile(fileInstance)
    if nil != storageErr {
        t.Fatalf("unexpected storage error: %v", storageErr)
    }

    for index := 0; index < 12; index++ {
        sessionId := strings.Repeat(strconv.Itoa(index%10), 32)

        if saveErr := storage.Save(sessionId, map[string]any{"padding": strings.Repeat("x", 64)}, 0); nil != saveErr {
            t.Fatalf("unexpected save error: %v", saveErr)
        }
    }

    large, largeErr := os.ReadFile(path)
    if nil != largeErr {
        t.Fatalf("unexpected read error: %v", largeErr)
    }

    for index := 0; index < 12; index++ {
        sessionId := strings.Repeat(strconv.Itoa(index%10), 32)

        if deleteErr := storage.Delete(sessionId); nil != deleteErr {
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

    reopened, reopenErr := NewFileStorageFromFile(fileInstance)
    if nil != reopenErr {
        t.Fatalf("the shrunk file did not decode, so a tail of the previous document survived: %v", reopenErr)
    }

    if 0 != len(reopened.sessionById) {
        t.Fatalf("expected an empty snapshot after every session was deleted, got %d", len(reopened.sessionById))
    }
}

func TestNewFileStorageFromPath_SweepsTheOrphanTemporaryFiles(t *testing.T) {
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

    storage, storageErr := NewFileStorageFromPath(path)
    if nil != storageErr {
        t.Fatalf("unexpected construction error: %v", storageErr)
    }
    defer func() {
        _ = storage.Close()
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

    storage, storageErr := NewFileStorageFromPathWithClock(filepath.Join(t.TempDir(), "sessions.json"), frozenClock)
    if nil != storageErr {
        t.Fatalf("storage error: %v", storageErr)
    }
    defer func() { _ = storage.Close() }()

    saveErr := storage.Save("session-1", map[string]any{"user": "editor"}, time.Hour)
    if nil != saveErr {
        t.Fatalf("save error: %v", saveErr)
    }

    _, exists, loadErr := storage.Load("session-1")
    if nil != loadErr || false == exists {
        t.Fatalf("expected the fresh session, got exists=%v err=%v", exists, loadErr)
    }

    frozenClock.Advance(2 * time.Hour)

    _, exists, loadErr = storage.Load("session-1")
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

    storage, newErr := NewFileStorageFromPathWithClock(storagePath, frozenClock)
    if nil != newErr {
        t.Fatalf("unexpected storage error: %v", newErr)
    }
    defer func() { _ = storage.Close() }()

    if saveErr := storage.Save("session-1", map[string]any{"user": "editor"}, time.Hour); nil != saveErr {
        t.Fatalf("save error: %v", saveErr)
    }

    if saveErr := storage.Save("session-2", map[string]any{"user": "admin"}, time.Hour); nil != saveErr {
        t.Fatalf("save error: %v", saveErr)
    }

    _, exists, loadErr := storage.Load("session-1")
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

    storage, newErr := NewFileStorageFromPathWithClock(storagePath, frozenClock)
    if nil != newErr {
        t.Fatalf("unexpected storage error: %v", newErr)
    }
    defer func() { _ = storage.Close() }()

    if saveErr := storage.Save("session-1", map[string]any{"user": "editor"}, time.Hour); nil != saveErr {
        t.Fatalf("save error: %v", saveErr)
    }

    frozenClock.TravelTo(frozenTime.Add(time.Hour).Add(-time.Nanosecond))

    _, exists, loadErr := storage.Load("session-1")
    if nil != loadErr {
        t.Fatalf("load error: %v", loadErr)
    }

    if false == exists {
        t.Fatalf("expected the session to survive the last nanosecond before its expiry")
    }

    frozenClock.TravelTo(frozenTime.Add(time.Hour))

    _, exists, loadErr = storage.Load("session-1")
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

    storage, storageErr := NewFileStorageFromPath(path)
    if nil == storageErr {
        _ = storage.Close()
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

    handleStorage, handleErr := NewFileStorageFromFile(fileInstance)
    if nil == handleErr {
        _ = handleStorage.Close()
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

    storage, storageErr := NewFileStorageFromPath(path)
    if nil != storageErr {
        t.Fatalf("unexpected construction error: %v", storageErr)
    }
    defer func() {
        _ = storage.Close()
    }()

    if _, statErr := os.Stat(orphanPath); false == os.IsNotExist(statErr) {
        t.Fatalf("expected the orphan of the long basename swept away, stat answered %v", statErr)
    }

    if saveErr := storage.Save("session-id", map[string]any{"user": "u"}, time.Hour); nil != saveErr {
        t.Fatalf("expected a save under a basename of 255 bytes, got %v", saveErr)
    }

    entries, readErr := os.ReadDir(directory)
    if nil != readErr || 1 != len(entries) || filepath.Base(path) != entries[0].Name() {
        t.Fatalf("expected only the snapshot in the directory, got %v, %v", entries, readErr)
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

/* the encoder of Go 1.27 walks a marshaler's whole chain for this sentinel, so the answer ends its walk before the cycle */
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

    storage, storageErr := NewFileStorageFromFile(fileInstance)
    if nil != storageErr {
        t.Fatalf("unexpected storage error: %s", storageErr.Error())
    }

    var failure error
    value := map[string]any{"custom": failingMarshalValue{failure: &failure}}

    for _, sessionId := range []string{"kept", "deleted"} {
        if saveErr := storage.Save(sessionId, value, time.Minute); nil != saveErr {
            t.Fatalf("unexpected save error: %s", saveErr.Error())
        }
    }

    failure = newCyclicChainError()

    assertReturnsOnACyclicChain(t, func() {
        if saveErr := storage.Save("refused", value, time.Minute); nil == saveErr {
            t.Error("expected the save to carry the value's failure")
        }

        if deleteErr := storage.Delete("deleted"); nil == deleteErr {
            t.Error("expected the delete to carry the value's failure")
        }
    })
}

func TestFileStorage_AValueNestedPastTheReadableDepthIsRefusedAtItsSave(t *testing.T) {
    for depth, isKept := range map[int]bool{9_997: true, 9_998: false, 10_000: false} {
        path := filepath.Join(t.TempDir(), "session.json")
        storage, openErr := NewFileStorageFromPath(path)
        if nil != openErr {
            t.Fatalf("depth %d: unexpected open error: %v", depth, openErr)
        }

        if saveErr := storage.Save("kept", map[string]any{"user": "a"}, time.Hour); nil != saveErr {
            t.Fatalf("depth %d: unexpected save error: %v", depth, saveErr)
        }

        var nested any
        if decodeErr := json.Unmarshal([]byte(strings.Repeat("[", depth)+strings.Repeat("]", depth)), &nested); nil != decodeErr {
            t.Fatalf("depth %d: unexpected decode error: %v", depth, decodeErr)
        }

        saveErr := storage.Save("nested", map[string]any{"value": nested}, time.Hour)
        if isKept != (nil == saveErr) {
            t.Fatalf("depth %d: expected kept %v, got %v", depth, isKept, saveErr)
        }

        if closeErr := storage.Close(); nil != closeErr {
            t.Fatalf("depth %d: unexpected close error: %v", depth, closeErr)
        }

        reopened, reopenErr := NewFileStorageFromPath(path)
        if nil != reopenErr {
            t.Fatalf("depth %d: unexpected reopen error: %v", depth, reopenErr)
        }

        if _, exists, loadErr := reopened.Load("kept"); nil != loadErr || false == exists {
            t.Fatalf("depth %d: expected the other session kept, got %v %v", depth, exists, loadErr)
        }

        _ = reopened.Close()
    }
}

func TestFileStorage_ANumberTooLargeToBeReadBackIsRefusedAtItsSave(t *testing.T) {
    for number, isKept := range map[json.Number]bool{"1": true, "1e308": true, "1e999": false, "-1e999": false} {
        path := filepath.Join(t.TempDir(), "session.json")
        storage, openErr := NewFileStorageFromPath(path)
        if nil != openErr {
            t.Fatalf("%s: unexpected open error: %v", number, openErr)
        }

        if saveErr := storage.Save("kept", map[string]any{"user": "a"}, time.Hour); nil != saveErr {
            t.Fatalf("%s: unexpected save error: %v", number, saveErr)
        }

        saveErr := storage.Save("number", map[string]any{"value": []any{number}}, time.Hour)
        if isKept != (nil == saveErr) {
            t.Fatalf("%s: expected kept %v, got %v", number, isKept, saveErr)
        }

        if nil != saveErr && true == strings.Contains(saveErr.Error(), "1e999") {
            t.Fatalf("%s: expected the refusal to leave the value out, got %v", number, saveErr)
        }

        if closeErr := storage.Close(); nil != closeErr {
            t.Fatalf("%s: unexpected close error: %v", number, closeErr)
        }

        reopened, reopenErr := NewFileStorageFromPath(path)
        if nil != reopenErr {
            t.Fatalf("%s: unexpected reopen error: %v", number, reopenErr)
        }

        if _, exists, loadErr := reopened.Load("kept"); nil != loadErr || false == exists {
            t.Fatalf("%s: expected the other session kept, got %v %v", number, exists, loadErr)
        }

        _ = reopened.Close()
    }
}
