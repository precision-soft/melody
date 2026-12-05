package session

import (
    "context"
    "errors"
    "sync"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/exception"
    sessioncontract "github.com/precision-soft/melody/v4/session/contract"
)

func TestIsValidSessionId(t *testing.T) {
    cases := map[string]bool{
        "":                                  false,
        "abc":                               false,
        "0123456789abcdef0123456789abcdef":  true,
        "0123456789ABCDEF0123456789ABCDEF":  false,
        "0123456789abcdef0123456789abcdeg":  false,
        "0123456789abcdef0123456789abcde ":  false,
        "0123456789abcdef0123456789abcde":   false,
        "0123456789abcdef0123456789abcdef0": false,
    }

    for value, expected := range cases {
        if result := isValidSessionId(value); expected != result {
            t.Fatalf("isValidSessionId(%q) = %v, want %v", value, result, expected)
        }
    }
}

func TestSession_AllReturnsCopy(t *testing.T) {
    sessionInstance := &Session{
        id:       "id",
        values:   map[string]any{"a": "b"},
        modified: false,
        cleared:  false,
    }

    all := sessionInstance.All()
    all["a"] = "changed"

    if "b" != sessionInstance.values["a"].(string) {
        t.Fatalf("expected isolation")
    }
}

func TestSession_DeleteMarksModifiedOnlyWhenKeyExists(t *testing.T) {
    sessionInstance := &Session{
        id:       "id",
        values:   map[string]any{},
        modified: false,
        cleared:  false,
    }

    sessionInstance.Delete("missing")
    if true == sessionInstance.IsModified() {
        t.Fatalf("expected not modified")
    }

    sessionInstance.Set("a", "b")
    if false == sessionInstance.IsModified() {
        t.Fatalf("expected modified")
    }
}

func TestSession_Clear_SetsClearedFlagAndClearsValues(t *testing.T) {
    storage := NewInMemoryStorage(InMemoryStorageConfig{})
    manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(30*time.Minute)})

    sessionInstance := mustSession(manager.NewSession(sessionRuntime()))
    sessionInstance.Set("a", "b")

    sessionInstance.Clear()

    if false == sessionInstance.IsCleared() {
        t.Fatalf("expected cleared")
    }

    if 0 != len(sessionInstance.All()) {
        t.Fatalf("expected empty all")
    }

    if true == sessionInstance.Has("a") {
        t.Fatalf("expected key removed")
    }
}

func TestSession_Delete_RemovesKey(t *testing.T) {
    storage := NewInMemoryStorage(InMemoryStorageConfig{})
    manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(30*time.Minute)})

    sessionInstance := mustSession(manager.NewSession(sessionRuntime()))
    sessionInstance.Set("a", "b")

    sessionInstance.Delete("a")

    if true == sessionInstance.Has("a") {
        t.Fatalf("expected deleted")
    }
}

func TestSession_String_ReturnsEmptyWhenMissing(t *testing.T) {
    storage := NewInMemoryStorage(InMemoryStorageConfig{})
    manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(30*time.Minute)})

    sessionInstance := mustSession(manager.NewSession(sessionRuntime()))

    if "" != sessionInstance.String("missing") {
        t.Fatalf("expected empty string")
    }
}

func TestSession_String_ReturnsEmptyForAValueThatIsNotAString(t *testing.T) {
    storage := NewInMemoryStorage(InMemoryStorageConfig{})
    defer storage.CloseWithContext(context.Background())

    manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(30*time.Minute)})

    sessionInstance := mustSession(manager.NewSession(sessionRuntime()))
    sessionInstance.Set("count", 12)
    sessionInstance.Set("name", "melody")

    if "" != sessionInstance.String("count") {
        t.Fatalf("expected a non-string value to answer the empty string, got %q", sessionInstance.String("count"))
    }

    if "melody" != sessionInstance.String("name") {
        t.Fatalf("expected a stored string to be handed back, got %q", sessionInstance.String("name"))
    }
}

var _ sessioncontract.Session = (*Session)(nil)

func TestSession_Clear_IsNotUndoneByALaterSet(t *testing.T) {
    storage := NewInMemoryStorage(InMemoryStorageConfig{})
    manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(30*time.Minute)})

    clearedSession, ok := mustSession(manager.NewSession(sessionRuntime())).(*Session)
    if false == ok {
        t.Fatalf("expected a session")
    }

    clearedSession.Clear()
    clearedSession.Set("a", "b")

    if false == clearedSession.IsCleared() {
        t.Fatalf("expected the cleared session to stay cleared after a write")
    }

    if false == clearedSession.IsModified() {
        t.Fatalf("expected the write to still mark the session modified")
    }

    if "b" != clearedSession.String("a") {
        t.Fatalf("expected the write itself to take effect, got %q", clearedSession.String("a"))
    }
}

func TestSession_ClearedSessionIsDeletedRatherThanSavedAfterALaterSet(t *testing.T) {
    storage := NewInMemoryStorage(InMemoryStorageConfig{})
    manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(30*time.Minute)})

    sessionInstance := mustSession(manager.NewSession(sessionRuntime()))
    sessionInstance.Set("userId", "u-1")

    if nil != manager.SaveSession(sessionRuntime(), sessionInstance) {
        t.Fatalf("unexpected error seeding the session")
    }

    sessionId := sessionInstance.Id()

    sessionInstance.Clear()
    sessionInstance.Set("flash", "you have been logged out")

    if nil != manager.SaveSession(sessionRuntime(), sessionInstance) {
        t.Fatalf("unexpected error saving the cleared session")
    }

    if _, exists, _ := storage.Load(sessionRuntime(), sessionId); true == exists {
        t.Fatalf("expected the cleared session to be deleted from storage rather than written back under the same id")
    }
}

func TestSession_AllReturnsACopyThatReachesNestedValues(t *testing.T) {
    instance := &Session{
        id: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
        values: map[string]any{
            "profile": map[string]any{"role": "user"},
            "tags":    []any{"a"},
        },
    }

    snapshot := instance.All()

    nested, ok := snapshot["profile"].(map[string]any)
    if false == ok {
        t.Fatalf("expected the nested map to survive the copy")
    }
    nested["role"] = "admin"

    nestedSlice, ok := snapshot["tags"].([]any)
    if false == ok {
        t.Fatalf("expected the nested slice to survive the copy")
    }
    nestedSlice[0] = "b"

    live, ok := instance.Get("profile").(map[string]any)
    if false == ok {
        t.Fatalf("expected the live nested map")
    }

    if "user" != live["role"] {
        t.Fatalf("expected the live session to be untouched by a write to the returned copy, got role %v", live["role"])
    }

    liveSlice, ok := instance.Get("tags").([]any)
    if false == ok {
        t.Fatalf("expected the live nested slice")
    }

    if "a" != liveSlice[0] {
        t.Fatalf("expected the live nested slice to be untouched, got %v", liveSlice[0])
    }
}

func TestSession_GetHandsOutACopyAtTheDepthAllCopiesAt(t *testing.T) {
    instance := &Session{
        id: "cccccccccccccccccccccccccccccccc",
        values: map[string]any{
            "profile": map[string]any{"role": "user"},
            "tags":    []any{"a"},
        },
    }

    nested, ok := instance.Get("profile").(map[string]any)
    if false == ok {
        t.Fatalf("expected the nested map")
    }
    nested["role"] = "admin"

    nestedSlice, ok := instance.Get("tags").([]any)
    if false == ok {
        t.Fatalf("expected the nested slice")
    }
    nestedSlice[0] = "b"

    if true == instance.IsModified() {
        t.Fatalf("expected a mutation of the copy to leave the session unmarked")
    }

    second, ok := instance.Get("profile").(map[string]any)
    if false == ok || "user" != second["role"] {
        t.Fatalf("expected the live session to be untouched by a write to the returned copy, got %v", second)
    }

    secondSlice, ok := instance.Get("tags").([]any)
    if false == ok || "a" != secondSlice[0] {
        t.Fatalf("expected the live nested slice to be untouched, got %v", secondSlice)
    }
}

func TestSession_SnapshotPairsTheFlagsWithTheValues(t *testing.T) {
    sessionInstance := &Session{
        id:     "1234567890abcdef1234567890abcdef",
        values: map[string]any{},
    }
    sessionInstance.Set("user", "alice")

    values, modified, cleared := sessionInstance.Snapshot()
    if false == modified || true == cleared {
        t.Fatalf("expected a modified live session, got modified=%v cleared=%v", modified, cleared)
    }
    if "alice" != values["user"] {
        t.Fatalf("expected the snapshot to carry the values, got %#v", values)
    }

    values["user"] = "mallory"
    if "alice" != sessionInstance.Get("user") {
        t.Fatalf("expected the snapshot to hand out a copy")
    }

    sessionInstance.Clear()

    values, modified, cleared = sessionInstance.Snapshot()
    if false == modified || false == cleared {
        t.Fatalf("expected the cleared latch in the snapshot, got modified=%v cleared=%v", modified, cleared)
    }
    if 0 != len(values) {
        t.Fatalf("expected the cleared snapshot to pair the flag with the emptied values, got %#v", values)
    }
}

func TestSession_SetDoesNotKeepTheCallersMapByReference(t *testing.T) {
    sessionInstance := &Session{id: "0123456789abcdef0123456789abcdef", values: map[string]any{}}

    callerOwnedMap := map[string]any{"seeded": 1}
    sessionInstance.Set("payload", callerOwnedMap)

    var waitGroup sync.WaitGroup
    waitGroup.Add(2)

    go func() {
        defer waitGroup.Done()
        for index := 0; index < 200; index++ {
            callerOwnedMap["written-by-the-caller"] = index
        }
    }()

    go func() {
        defer waitGroup.Done()
        for index := 0; index < 200; index++ {
            _, _, _ = sessionInstance.Snapshot()
        }
    }()

    waitGroup.Wait()

    stored, ok := sessionInstance.All()["payload"].(map[string]any)
    if false == ok {
        t.Fatalf("expected the stored payload to still be a map")
    }

    if _, leaked := stored["written-by-the-caller"]; true == leaked {
        t.Fatalf("expected the session to hold its own copy, but the caller's later write reached it")
    }
}

func TestSnapshot_RefusesANilSession(t *testing.T) {
    var typedNil *Session

    for _, sessionInstance := range []sessioncontract.Session{nil, typedNil} {
        func() {
            defer func() {
                recoveredError, isError := recover().(*exception.Error)
                if false == isError || "session is nil in snapshot" != recoveredError.Message() {
                    t.Fatalf("expected a nil session to be refused by name, got %v", recoveredError)
                }
            }()

            Snapshot(sessionInstance)
        }()
    }
}

func TestSessionAdmissionOwed_IsTrueOnlyForAConcreteSessionLoadedPending(t *testing.T) {
    storage := NewInMemoryStorage(InMemoryStorageConfig{})
    manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(time.Hour)})

    sessionId := "0123456789abcdef0123456789abcdef"
    if saveErr := storage.Save(sessionRuntime(), sessionId, map[string]any{SessionKeyAccount: "account-1", SessionKeyAdmissionPending: true}, bound.Of(time.Hour)); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    pending := mustSession(manager.Session(sessionRuntime(), sessionId))
    if false == AdmissionOwed(pending) {
        t.Fatal("expected a session loaded pending to owe its admission")
    }

    pending.(*Session).settleAdmission()
    if true == AdmissionOwed(pending) {
        t.Fatal("expected a settled admission owed no more")
    }

    if true == AdmissionOwed(mustSession(manager.NewSession(sessionRuntime()))) {
        t.Fatal("expected a minted session to owe nothing")
    }

    if true == AdmissionOwed(&foreignSession{id: sessionId, values: map[string]any{}}) {
        t.Fatal("expected a session the manager did not answer to owe nothing")
    }

    if true == AdmissionOwed(NewUnavailableSession(errors.New("down"))) {
        t.Fatal("expected an unavailable session to owe nothing")
    }
}
