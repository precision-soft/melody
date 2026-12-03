package session

import (
    "context"
    "errors"
    "os"
    "path/filepath"
    "strings"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/internal/legacyv3"
    serializercontract "github.com/precision-soft/melody/v4/serializer/contract"
)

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

    data, exists, loadErr := storage.Load(sessionRuntime(), "session-a")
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

    if saveErr := storage.Save(sessionRuntime(), "session-b", map[string]any{"k": "v"}, bound.Of(time.Hour)); nil != saveErr {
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

    if _, exists, _ := storage.Load(sessionRuntime(), "intruder"); true == exists {
        t.Fatalf("expected the sessions under another case left out")
    }

    if _, exists, _ := storage.Load(sessionRuntime(), "kept"); false == exists {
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

    if saveErr := storage.Save(sessionRuntime(), "abc", map[string]any{"k": "v"}, bound.Of(time.Hour)); nil != saveErr {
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

func TestReplaySessionJournal_AHeaderOrARecordWithoutTheMarkerReadsAsTheTornTail(t *testing.T) {
    unmarkedHeader := "{\"operation\":\"header\",\"version\":1,\"snapshot\":\"\"}\n" + "{\"_melody\":4,\"operation\":\"save\",\"id\":\"after-header\"}\n"
    unmarkedRecord := string(encodeSessionJournalHeader("")) + "{\"_melody\":4,\"operation\":\"save\",\"id\":\"marked\"}\n" + "{\"operation\":\"save\",\"id\":\"unmarked\"}\n"

    for name, testCase := range map[string]struct {
        content  string
        replayed int
        reset    bool
    }{
        "an unmarked header": {content: unmarkedHeader, replayed: 0, reset: true},
        "an unmarked record": {content: unmarkedRecord, replayed: 1, reset: false},
    } {
        journalPath := filepath.Join(t.TempDir(), "session.json.journal")
        if writeErr := os.WriteFile(journalPath, []byte(testCase.content), 0o600); nil != writeErr {
            t.Fatalf("%s: write: %v", name, writeErr)
        }

        journal, openErr := os.OpenFile(journalPath, os.O_RDWR, 0o600)
        if nil != openErr {
            t.Fatalf("%s: open: %v", name, openErr)
        }

        sessionById := map[string]fileSessionEntry{}
        replay, replayErr := replaySessionJournal(journal, "", sessionById)
        _ = journal.Close()

        if nil != replayErr || testCase.replayed != replay.replayed || testCase.reset != replay.reset || false == replay.tailCut {
            t.Fatalf("%s: expected %d replayed, reset %t and the tail cut, got %+v %v", name, testCase.replayed, testCase.reset, replay, replayErr)
        }

        if _, unmarked := sessionById["unmarked"]; true == unmarked {
            t.Fatalf("%s: expected the unmarked record not applied", name)
        }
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
