package session

import (
    "context"
    "errors"
    "fmt"
    "strings"
    "sync"
    "sync/atomic"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/clock"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/internal/testhelper"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    sessioncontract "github.com/precision-soft/melody/v4/session/contract"
)

type nilMapStorage struct{}

func (instance *nilMapStorage) Load(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.LoadOptions) (sessioncontract.LoadResult, error) {
    return sessioncontract.LoadResult{Values: nil, Found: true}, nil
}

func (instance *nilMapStorage) Save(runtimeInstance containercontract.Runtime, sessionId string, data map[string]any, ttl bound.Duration, options sessioncontract.SaveOptions) error {
    return nil
}

func (instance *nilMapStorage) Delete(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.DeleteOptions) error {
    return nil
}

func (instance *nilMapStorage) CloseWithContext(closeContext context.Context) error {
    return nil
}

type ttlRecordingStorage struct {
    savedTtl bound.Duration
}

func (instance *ttlRecordingStorage) Load(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.LoadOptions) (sessioncontract.LoadResult, error) {
    return sessioncontract.LoadResult{}, nil
}

func (instance *ttlRecordingStorage) Save(runtimeInstance containercontract.Runtime, sessionId string, data map[string]any, ttl bound.Duration, options sessioncontract.SaveOptions) error {
    instance.savedTtl = ttl

    return nil
}

func (instance *ttlRecordingStorage) Delete(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.DeleteOptions) error {
    return nil
}

func (instance *ttlRecordingStorage) CloseWithContext(closeContext context.Context) error {
    return nil
}

type probeFailingStorage struct{}

var errProbeStorageUnavailable = exception.NewError("the probe storage is unavailable", nil, nil)

func (instance *probeFailingStorage) Load(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.LoadOptions) (sessioncontract.LoadResult, error) {
    return sessioncontract.LoadResult{}, exception.MarkInfrastructureFailure(errProbeStorageUnavailable)
}

func (instance *probeFailingStorage) Save(runtimeInstance containercontract.Runtime, sessionId string, data map[string]any, ttl bound.Duration, options sessioncontract.SaveOptions) error {
    return nil
}

func (instance *probeFailingStorage) Delete(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.DeleteOptions) error {
    return nil
}

func (instance *probeFailingStorage) CloseWithContext(closeContext context.Context) error {
    return nil
}

type writeFailingStorage struct{}

var errWriteStorageUnavailable = exception.NewError("the write storage is unavailable", nil, nil)

func (instance *writeFailingStorage) Load(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.LoadOptions) (sessioncontract.LoadResult, error) {
    return sessioncontract.LoadResult{}, nil
}

func (instance *writeFailingStorage) Save(runtimeInstance containercontract.Runtime, sessionId string, data map[string]any, ttl bound.Duration, options sessioncontract.SaveOptions) error {
    return exception.MarkInfrastructureFailure(errWriteStorageUnavailable)
}

func (instance *writeFailingStorage) Delete(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.DeleteOptions) error {
    return exception.MarkInfrastructureFailure(errWriteStorageUnavailable)
}

func (instance *writeFailingStorage) CloseWithContext(closeContext context.Context) error {
    return nil
}

func assertMarkedStorageError(t *testing.T, err error, storageErr error) {
    t.Helper()

    if nil == err {
        t.Fatalf("expected the storage error, got nil")
    }

    if false == exception.ChainIs(err, storageErr) {
        t.Fatalf("expected the storage error in the chain, got %v", err)
    }

    if false == exception.IsInfrastructureFailure(err) {
        t.Fatalf("expected the storage error marked as an infrastructure failure, got %v", err)
    }
}

func TestManager_NewSession_TheCollisionExhaustionIsNotMarked(t *testing.T) {
    manager := NewManager(&nilMapStorage{}, ManagerConfig{Ttl: bound.Of(time.Minute)})

    sessionInstance, mintErr := manager.NewSession(sessionRuntime())
    if nil != sessionInstance {
        t.Fatalf("expected no session when every candidate id is taken")
    }

    if nil == mintErr || "could not generate unique session id" != mintErr.Error() {
        t.Fatalf("expected the exhaustion error, got %v", mintErr)
    }

    if true == exception.IsInfrastructureFailure(mintErr) {
        t.Fatalf("expected the exhaustion error unmarked, since no storage failed")
    }
}

func TestManager_NewSessionAnswersTheStorageErrorMarked(t *testing.T) {
    manager := NewManager(&probeFailingStorage{}, ManagerConfig{Ttl: bound.Of(time.Minute)})

    sessionInstance, mintErr := manager.NewSession(sessionRuntime())
    if nil != sessionInstance {
        t.Fatalf("expected no session when the storage probe fails")
    }

    assertMarkedStorageError(t, mintErr, errProbeStorageUnavailable)
}

func TestManager_SaveAndDeleteAnswerTheStorageErrorMarked(t *testing.T) {
    manager := NewManager(&writeFailingStorage{}, ManagerConfig{Ttl: bound.Of(time.Minute)})

    sessionInstance := mustSession(manager.NewSession(sessionRuntime()))
    sessionInstance.Set("user", "alice")

    assertMarkedStorageError(t, manager.SaveSession(sessionRuntime(), sessionInstance), errWriteStorageUnavailable)
    assertMarkedStorageError(t, manager.DeleteSession(sessionRuntime(), sessionInstance.Id()), errWriteStorageUnavailable)
}

type deleteFailingStorage struct {
    held map[string]map[string]any
}

func (instance *deleteFailingStorage) Load(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.LoadOptions) (sessioncontract.LoadResult, error) {
    data, exists := instance.held[sessionId]

    return sessioncontract.LoadResult{Values: data, Found: exists}, nil
}

func (instance *deleteFailingStorage) Save(runtimeInstance containercontract.Runtime, sessionId string, data map[string]any, ttl bound.Duration, options sessioncontract.SaveOptions) error {
    if nil == instance.held {
        instance.held = make(map[string]map[string]any)
    }

    instance.held[sessionId] = data

    return nil
}

func (instance *deleteFailingStorage) Delete(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.DeleteOptions) error {
    return exception.NewError("the probe storage refuses to delete", nil, nil)
}

func (instance *deleteFailingStorage) CloseWithContext(closeContext context.Context) error {
    return nil
}

func TestManager_SessionAnswersTheStorageErrorMarked(t *testing.T) {
    manager := NewManager(&probeFailingStorage{}, ManagerConfig{Ttl: bound.Of(time.Minute)})

    sessionInstance, loadErr := manager.Session(sessionRuntime(), "0123456789abcdef0123456789abcdef")
    if nil != sessionInstance {
        t.Fatalf("expected no session when the storage cannot answer")
    }

    assertMarkedStorageError(t, loadErr, errProbeStorageUnavailable)
}

func TestManager_SessionAnswersNoErrorForAnIdTheStorageDoesNotHold(t *testing.T) {
    manager := NewManager(&ttlRecordingStorage{}, ManagerConfig{Ttl: bound.Of(time.Minute)})

    sessionInstance, loadErr := manager.Session(sessionRuntime(), "0123456789abcdef0123456789abcdef")
    if nil != sessionInstance || nil != loadErr {
        t.Fatalf("expected neither a session nor an error for an id the storage does not hold, got %v, %v", sessionInstance, loadErr)
    }
}

func TestManager_Session_AcceptsAStoredSessionWithNoValues(t *testing.T) {
    manager := NewManager(&nilMapStorage{}, ManagerConfig{Ttl: bound.Of(time.Minute)})

    sessionInstance := mustSession(manager.Session(sessionRuntime(), "0123456789abcdef0123456789abcdef"))
    if nil == sessionInstance {
        t.Fatalf("expected a session for an id the storage reports as existing")
    }

    sessionInstance.Set("k", "v")

    if "v" != sessionInstance.String("k") {
        t.Fatalf("expected the session to be writable, got %q", sessionInstance.String("k"))
    }
}

func TestManager_RegenerateSession_KeepsTheOriginalWhenTheDeleteFails(t *testing.T) {
    manager := NewManager(&deleteFailingStorage{}, ManagerConfig{Ttl: bound.Of(time.Minute)})

    sessionInstance := mustSession(manager.NewSession(sessionRuntime()))
    sessionInstance.Set("user", "alice")

    if saveErr := manager.SaveSession(sessionRuntime(), sessionInstance); nil != saveErr {
        t.Fatalf("unexpected error storing the session: %v", saveErr)
    }

    rotated, rotateErr := manager.RegenerateSession(sessionRuntime(), sessionInstance)
    if nil == rotateErr {
        t.Fatalf("expected the rotation to fail when the previous entry cannot be removed")
    }

    if nil != rotated {
        t.Fatalf("expected no rotated session when the rotation failed")
    }

    if true == sessionInstance.IsCleared() {
        t.Fatalf("expected the original session to stay usable when the rotation failed")
    }

    if saveErr := manager.SaveSession(sessionRuntime(), sessionInstance); nil != saveErr {
        t.Fatalf("expected the session whose entry could not be removed to stay saveable, got %s", saveErr.Error())
    }
}

func TestNewManager_PanicsWhenStorageIsNil(t *testing.T) {
    testhelper.AssertPanicsWithError(t, func() {
        _ = NewManager(nil, ManagerConfig{Ttl: bound.Of(time.Minute)})
    }, "session storage is nil")
}

func TestManager_Session_ReturnsNilWhenIdEmpty(t *testing.T) {
    manager := NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{Ttl: bound.Of(time.Minute)})

    value := mustSession(manager.Session(sessionRuntime(), ""))
    if nil != value {
        t.Fatalf("expected nil")
    }
}

func TestManager_Session_ReturnsNilWhenNotFound(t *testing.T) {
    manager := NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{Ttl: bound.Of(time.Minute)})

    value := mustSession(manager.Session(sessionRuntime(), "0123456789abcdef0123456789abcdef"))
    if nil != value {
        t.Fatalf("expected nil")
    }
}

func TestManager_Session_ReturnsNilWhenIdIsMalformed(t *testing.T) {
    manager := NewManager(&nilMapStorage{}, ManagerConfig{Ttl: bound.Of(time.Minute)})

    if nil != mustSession(manager.Session(sessionRuntime(), "abc")) {
        t.Fatalf("expected nil for too-short id")
    }

    if nil != mustSession(manager.Session(sessionRuntime(), "0123456789ABCDEF0123456789ABCDEF")) {
        t.Fatalf("expected nil for uppercase hex id")
    }

    if nil != mustSession(manager.Session(sessionRuntime(), "0123456789abcdef0123456789abcdeg")) {
        t.Fatalf("expected nil for non-hex id")
    }

    tooLong := "0123456789abcdef0123456789abcdef0"
    if nil != mustSession(manager.Session(sessionRuntime(), tooLong)) {
        t.Fatalf("expected nil for too-long id")
    }
}

func TestManager_Session_NormalizesNilValuesMap(t *testing.T) {
    manager := NewManager(&nilMapStorage{}, ManagerConfig{Ttl: bound.Of(time.Minute)})

    sessionInstance := mustSession(manager.Session(sessionRuntime(), "0123456789abcdef0123456789abcdef"))
    if nil == sessionInstance {
        t.Fatalf("expected session")
    }

    err := func() (returnedErr error) {
        defer func() {
            recoveredValue := recover()
            if nil != recoveredValue {
                returnedErr = exception.NewError("unexpected panic", nil, nil)
            }
        }()

        sessionInstance.Set("k", "v")
        return nil
    }()
    if nil != err {
        t.Fatalf("expected no panic")
    }

    if "v" != sessionInstance.String("k") {
        t.Fatalf("expected stored value")
    }
}

func TestManager_NewSession_HasId(t *testing.T) {
    storage := NewInMemoryStorage(InMemoryStorageConfig{})
    manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(30 * time.Minute)})

    sessionInstance := mustSession(manager.NewSession(sessionRuntime()))
    if "" == sessionInstance.Id() {
        t.Fatalf("expected id")
    }
}

func TestManager_NewSession_GeneratesUniqueId(t *testing.T) {
    manager := NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{Ttl: bound.Of(time.Minute)})

    s1 := mustSession(manager.NewSession(sessionRuntime()))
    s2 := mustSession(manager.NewSession(sessionRuntime()))

    if "" == s1.Id() || "" == s2.Id() {
        t.Fatalf("expected ids")
    }

    if s1.Id() == s2.Id() {
        t.Fatalf("expected unique ids")
    }
}

func TestManager_SaveAndLoad_RoundTrip(t *testing.T) {
    storage := NewInMemoryStorage(InMemoryStorageConfig{})
    manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(30 * time.Minute)})

    sessionInstance := mustSession(manager.NewSession(sessionRuntime()))

    sessionInstance.Set("a", "b")

    if false == sessionInstance.IsModified() {
        t.Fatalf("expected modified")
    }

    err := manager.SaveSession(sessionRuntime(), sessionInstance)
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    loaded := mustSession(manager.Session(sessionRuntime(), sessionInstance.Id()))
    if nil == loaded {
        t.Fatalf("expected loaded session")
    }

    if "b" != loaded.String("a") {
        t.Fatalf("unexpected value")
    }
}

func TestManager_SaveSession_ReturnsErrorWhenSessionNil(t *testing.T) {
    manager := NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{Ttl: bound.Of(time.Minute)})

    err := manager.SaveSession(sessionRuntime(), nil)
    if nil == err {
        t.Fatalf("expected error")
    }
}

func TestManager_SaveSession_ReturnsErrorWhenSessionIdEmpty(t *testing.T) {
    manager := NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{Ttl: bound.Of(time.Minute)})

    sessionInstance := &Session{
        id:       "",
        values:   map[string]any{"a": "b"},
        modified: true,
        cleared:  false,
    }

    err := manager.SaveSession(sessionRuntime(), sessionInstance)
    if nil == err {
        t.Fatalf("expected error")
    }
}

func TestManager_SaveSession_RefusesAMalformedIdBeforeTheStorage(t *testing.T) {
    manager := NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{Ttl: bound.Of(time.Minute)})

    sessionInstance := &Session{id: "not-a-session-id", values: map[string]any{"a": "b"}, modified: true}

    if saveErr := manager.SaveSession(sessionRuntime(), sessionInstance); nil == saveErr || false == strings.Contains(saveErr.Error(), "session id is invalid in save session") {
        t.Fatalf("expected the manager's malformed id refusal, got %v", saveErr)
    }
}

func TestManager_DeleteSession_RemovesSession(t *testing.T) {
    storage := NewInMemoryStorage(InMemoryStorageConfig{})
    manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(30 * time.Minute)})

    sessionInstance := mustSession(manager.NewSession(sessionRuntime()))
    sessionInstance.Set("a", "b")

    err := manager.SaveSession(sessionRuntime(), sessionInstance)
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    err = manager.DeleteSession(sessionRuntime(), sessionInstance.Id())
    if nil != err {
        t.Fatalf("unexpected error: %v", err)
    }

    loaded := mustSession(manager.Session(sessionRuntime(), sessionInstance.Id()))
    if nil != loaded {
        t.Fatalf("expected nil session after delete")
    }
}

func TestManager_DeleteSession_ReturnsErrorWhenIdEmpty(t *testing.T) {
    manager := NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{Ttl: bound.Of(time.Minute)})

    err := manager.DeleteSession(sessionRuntime(), "")
    if nil == err {
        t.Fatalf("expected error")
    }
}

func TestManager_DeleteSession_ReturnsErrorWhenIdIsMalformed(t *testing.T) {
    manager := NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{Ttl: bound.Of(time.Minute)})

    err := manager.DeleteSession(sessionRuntime(), "not-a-valid-hex-id")
    if nil == err {
        t.Fatalf("expected error for malformed id")
    }
}

func TestManager_RegenerateSession_MintsANewIdAndDropsTheOldEntry(t *testing.T) {
    storage := NewInMemoryStorage(InMemoryStorageConfig{})
    manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(30 * time.Minute)})

    original := mustSession(manager.NewSession(sessionRuntime()))
    original.Set("userId", "u-1")

    saveErr := manager.SaveSession(sessionRuntime(), original)
    if nil != saveErr {
        t.Fatalf("unexpected error: %v", saveErr)
    }

    originalId := original.Id()

    rotated, regenerateErr := manager.RegenerateSession(sessionRuntime(), original)
    if nil != regenerateErr {
        t.Fatalf("unexpected error: %v", regenerateErr)
    }

    if originalId == rotated.Id() {
        t.Fatalf("expected a fresh session id after the rotation")
    }

    if "u-1" != rotated.String("userId") {
        t.Fatalf("expected the values to survive the rotation, got %q", rotated.String("userId"))
    }

    if false == rotated.IsModified() {
        t.Fatalf("expected the rotated session to be modified so the response path stores it")
    }

    if nil != mustSession(manager.Session(sessionRuntime(), originalId)) {
        t.Fatalf("expected the pre-rotation entry to be gone from storage")
    }
}

func TestManager_RegenerateSession_MarksTheAbandonedSessionCleared(t *testing.T) {
    manager := NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{Ttl: bound.Of(30 * time.Minute)})

    original := mustSession(manager.NewSession(sessionRuntime()))
    original.Set("userId", "u-1")

    saveErr := manager.SaveSession(sessionRuntime(), original)
    if nil != saveErr {
        t.Fatalf("unexpected error: %v", saveErr)
    }

    rotated, regenerateErr := manager.RegenerateSession(sessionRuntime(), original)
    if nil != regenerateErr {
        t.Fatalf("unexpected error: %v", regenerateErr)
    }

    if false == original.IsCleared() {
        t.Fatalf("expected the abandoned session to be marked cleared so a forgotten republish logs the client out")
    }

    if true == rotated.IsCleared() {
        t.Fatalf("expected the rotated session to be live")
    }

    if "u-1" != rotated.String("userId") {
        t.Fatalf("expected clearing the abandoned session to leave the carried-over values alone, got %q", rotated.String("userId"))
    }
}

func TestManager_RegenerateSession_ReturnsErrorWhenSessionIsNil(t *testing.T) {
    manager := NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{Ttl: bound.Of(time.Minute)})

    rotated, err := manager.RegenerateSession(sessionRuntime(), nil)
    if nil == err {
        t.Fatalf("expected error")
    }

    if nil != rotated {
        t.Fatalf("expected no session when the rotation failed")
    }
}

func TestManager_RegenerateSession_ReturnsErrorWhenIdIsMalformed(t *testing.T) {
    manager := NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{Ttl: bound.Of(time.Minute)})

    sessionInstance := &Session{
        id:       "not-a-valid-hex-id",
        values:   map[string]any{"a": "b"},
        modified: false,
        cleared:  false,
    }

    rotated, err := manager.RegenerateSession(sessionRuntime(), sessionInstance)
    if nil == err {
        t.Fatalf("expected error for a malformed id")
    }

    if nil != rotated {
        t.Fatalf("expected no session when the rotation failed")
    }

    if "not-a-valid-hex-id" != sessionInstance.Id() {
        t.Fatalf("expected the original session to be left untouched by a failed rotation")
    }
}

func TestManager_RegenerateSession_AbandonmentSurvivesALaterWriteToTheOriginal(t *testing.T) {
    manager := NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{Ttl: bound.Of(30 * time.Minute)})

    original := mustSession(manager.NewSession(sessionRuntime()))
    original.Set("userId", "anonymous")

    saveErr := manager.SaveSession(sessionRuntime(), original)
    if nil != saveErr {
        t.Fatalf("unexpected error: %v", saveErr)
    }

    originalId := original.Id()

    rotated, regenerateErr := manager.RegenerateSession(sessionRuntime(), original)
    if nil != regenerateErr {
        t.Fatalf("unexpected error: %v", regenerateErr)
    }

    original.Set("userId", "u-1")

    if false == original.IsCleared() {
        t.Fatalf("expected a write to the abandoned session to leave it cleared, so the rotation cannot be undone")
    }

    if nil != manager.SaveSession(sessionRuntime(), original) {
        t.Fatalf("unexpected error saving the abandoned session")
    }

    if nil != mustSession(manager.Session(sessionRuntime(), originalId)) {
        t.Fatalf("expected the rotated-away id to stay gone from storage instead of being re-created under the authenticated identity")
    }

    if true == rotated.IsCleared() {
        t.Fatalf("expected the rotated session to stay live")
    }

    rotated.Set("userId", "u-1")

    if nil != manager.SaveSession(sessionRuntime(), rotated) {
        t.Fatalf("unexpected error saving the rotated session")
    }

    reloaded := mustSession(manager.Session(sessionRuntime(), rotated.Id()))
    if nil == reloaded {
        t.Fatalf("expected the rotated session to be storable")
    }

    if "u-1" != reloaded.String("userId") {
        t.Fatalf("expected the rotated session to carry the identity, got %q", reloaded.String("userId"))
    }
}

func TestManager_SaveSessionRefusesATypedNilSession(t *testing.T) {
    manager := NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{Ttl: bound.Of(time.Minute)})

    var typedNil *Session

    err := manager.SaveSession(sessionRuntime(), typedNil)
    if nil == err {
        t.Fatalf("expected a typed nil session to be refused")
    }

    if "session is nil in save session" != err.Error() {
        t.Fatalf("expected the nil-session error, got %q", err.Error())
    }
}

func TestManager_SaveSessionRefusesAnIdTheDeletePathWouldRefuse(t *testing.T) {
    storage := NewInMemoryStorage(InMemoryStorageConfig{})
    manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(time.Minute)})

    foreign := &foreignIdSession{id: "abc", modified: true}

    err := manager.SaveSession(sessionRuntime(), foreign)
    if nil == err {
        t.Fatalf("expected an id the delete path refuses to be refused by the save path too")
    }

    if loadResult, _ := storage.Load(sessionRuntime(), "abc", sessioncontract.LoadOptions{}); true == loadResult.Found {
        t.Fatalf("expected nothing to be stored under an id that can never be read back")
    }
}

func TestNewManager_ATtlBelowOneSecondIsRefusedByName(t *testing.T) {
    for _, refusedTtl := range []time.Duration{-time.Hour, 0, 500 * time.Millisecond, time.Second - time.Nanosecond} {
        assertSessionFieldPanic(t, "the limit is below its minimum", "ManagerConfig.Ttl", func() {
            _ = NewManager(&nilMapStorage{}, ManagerConfig{Ttl: bound.Of(refusedTtl)})
        })
    }
}

func TestNewManager_AnAbsentTtlIsADayAndUnlimitedIsNoExpiry(t *testing.T) {
    defaultManager := NewManager(&nilMapStorage{}, ManagerConfig{})
    if bound.Of(24*time.Hour) != defaultManager.ttl {
        t.Fatalf("expected an absent ttl to be 24h, got %s", defaultManager.ttl)
    }

    unlimitedManager := NewManager(&nilMapStorage{}, ManagerConfig{Ttl: bound.UnlimitedDuration()})
    if false == unlimitedManager.ttl.IsUnlimited() {
        t.Fatalf("expected an unlimited ttl to be handed to the storage as unlimited, got %s", unlimitedManager.ttl)
    }
}

func TestManager_HandsTheStorageItsTtlAsDeclared(t *testing.T) {
    for _, row := range []struct {
        name   string
        config ManagerConfig
        check  func(ttl bound.Duration) bool
    }{
        {"absent is the day default", ManagerConfig{}, func(ttl bound.Duration) bool { return bound.Of(24*time.Hour) == ttl }},
        {"unlimited stays unlimited", ManagerConfig{Ttl: bound.UnlimitedDuration()}, func(ttl bound.Duration) bool { return true == ttl.IsUnlimited() }},
    } {
        t.Run(row.name, func(t *testing.T) {
            storage := &ttlRecordingStorage{}
            manager := NewManager(storage, row.config)

            created := mustSession(manager.NewSession(sessionRuntime()))
            created.Set("userId", "u-1")
            if saveErr := manager.SaveSession(sessionRuntime(), created); nil != saveErr {
                t.Fatalf("unexpected error: %v", saveErr)
            }

            if true == storage.savedTtl.IsAbsent() || false == row.check(storage.savedTtl) {
                t.Fatalf("unexpected ttl handed to the storage: %s", storage.savedTtl)
            }
        })
    }
}

func TestNewManager_AcceptsExactlyOneSecond(t *testing.T) {
    manager := NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{Ttl: bound.Of(time.Second)})
    if nil == manager {
        t.Fatalf("expected a one-second ttl to be accepted")
    }
}

type foreignIdSession struct {
    id       string
    modified bool
    cleared  bool
}

func (instance *foreignIdSession) Id() string           { return instance.id }
func (instance *foreignIdSession) Get(string) any       { return nil }
func (instance *foreignIdSession) String(string) string { return "" }
func (instance *foreignIdSession) Set(string, any)      {}
func (instance *foreignIdSession) Has(string) bool      { return false }
func (instance *foreignIdSession) Delete(string)        {}
func (instance *foreignIdSession) Clear()               { instance.cleared = true }
func (instance *foreignIdSession) All() map[string]any  { return map[string]any{"a": 1} }
func (instance *foreignIdSession) IsModified() bool     { return instance.modified }
func (instance *foreignIdSession) IsCleared() bool      { return instance.cleared }
func (instance *foreignIdSession) Snapshot() (map[string]any, bool, bool) {
    return instance.All(), instance.modified, instance.cleared
}

func TestManager_ADeletedSessionCannotBeSavedBackByAnInFlightRequest(t *testing.T) {
    storage := NewInMemoryStorage(InMemoryStorageConfig{})
    manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(time.Minute)})

    victim := mustSession(manager.NewSession(sessionRuntime()))
    victim.Set("userId", "u-42")

    if nil != manager.SaveSession(sessionRuntime(), victim) {
        t.Fatalf("unexpected error seeding the session")
    }

    sessionId := victim.Id()

    concurrentView := mustSession(manager.Session(sessionRuntime(), sessionId))
    if nil == concurrentView {
        t.Fatalf("expected the concurrent request to load the session")
    }

    victim.Clear()
    if nil != manager.SaveSession(sessionRuntime(), victim) {
        t.Fatalf("unexpected error deleting the session on logout")
    }

    if loadResult, _ := storage.Load(sessionRuntime(), sessionId, sessioncontract.LoadOptions{}); true == loadResult.Found {
        t.Fatalf("expected the logout to have removed the session")
    }

    concurrentView.Set("lastSeen", "now")

    saveErr := manager.SaveSession(sessionRuntime(), concurrentView)
    if nil == saveErr {
        t.Fatalf("expected the in-flight request to be refused the write")
    }

    if false == errors.Is(saveErr, ErrSessionDeleted) {
        t.Fatalf("expected the refusal to carry ErrSessionDeleted, got %v", saveErr)
    }

    if loadResult, _ := storage.Load(sessionRuntime(), sessionId, sessioncontract.LoadOptions{}); true == loadResult.Found {
        t.Fatalf("expected the deleted session to stay deleted rather than being resurrected under the same id")
    }
}

func TestManager_ARotatedAwayIdCannotBeSavedBackByAnInFlightRequest(t *testing.T) {
    storage := NewInMemoryStorage(InMemoryStorageConfig{})
    manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(time.Minute)})

    original := mustSession(manager.NewSession(sessionRuntime()))
    original.Set("userId", "u-42")

    if nil != manager.SaveSession(sessionRuntime(), original) {
        t.Fatalf("unexpected error seeding the session")
    }

    previousId := original.Id()

    concurrentView := mustSession(manager.Session(sessionRuntime(), previousId))
    if nil == concurrentView {
        t.Fatalf("expected the concurrent request to load the session")
    }

    if _, err := manager.RegenerateSession(sessionRuntime(), original); nil != err {
        t.Fatalf("unexpected error rotating the session: %v", err)
    }

    concurrentView.Set("lastSeen", "now")

    saveErr := manager.SaveSession(sessionRuntime(), concurrentView)
    if nil == saveErr {
        t.Fatalf("expected the in-flight request to be refused the write to the rotated-away id")
    }

    if false == errors.Is(saveErr, ErrSessionDeleted) {
        t.Fatalf("expected the refusal to carry ErrSessionDeleted, got %v", saveErr)
    }

    if loadResult, _ := storage.Load(sessionRuntime(), previousId, sessioncontract.LoadOptions{}); true == loadResult.Found {
        t.Fatalf("expected the rotated-away id to stay gone")
    }
}

func TestManager_TombstonesArePrunedByTheRetentionWindow(t *testing.T) {
    manager := NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{Ttl: bound.Of(time.Minute)})

    staleId := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
    freshId := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

    manager.buryTombstoneAt(staleId, time.Now().Add(-managerTombstoneRetentionRule.Default-time.Minute))

    if true == manager.isTombstoned(staleId) {
        t.Fatalf("expected a tombstone older than the retention window to have lapsed")
    }

    manager.buryTombstone(freshId)

    manager.tombstoneMutex.Lock()
    _, staleStillHeld := manager.deletedAtById[staleId]
    entryCount := len(manager.deletedAtById)
    manager.tombstoneMutex.Unlock()

    if true == staleStillHeld {
        t.Fatalf("expected the lapsed tombstone to be pruned by the next burial")
    }

    if 1 != entryCount {
        t.Fatalf("expected only the fresh tombstone to remain, got %d entries", entryCount)
    }

    if false == manager.isTombstoned(freshId) {
        t.Fatalf("expected the fresh tombstone to be held")
    }
}

func TestManager_ClosePassesThroughOnlyForAnOwnedStorage(t *testing.T) {
    injected := &closeCountingStorage{}
    if nil != NewManager(injected, ManagerConfig{Ttl: bound.Of(time.Minute)}).CloseWithContext(t.Context()) {
        t.Fatalf("unexpected error closing the manager")
    }

    if 0 != injected.closeCount {
        t.Fatalf("expected an injected storage to be left open, it was closed %d time(s)", injected.closeCount)
    }

    owned := &closeCountingStorage{}
    if nil != NewManager(owned, ManagerConfig{Ttl: bound.Of(time.Minute), OwnsStorage: true}).CloseWithContext(t.Context()) {
        t.Fatalf("unexpected error closing the owning manager")
    }

    if 1 != owned.closeCount {
        t.Fatalf("expected an owned storage to be closed exactly once, got %d", owned.closeCount)
    }
}

type closeCountingStorage struct {
    closeCount int
}

func (instance *closeCountingStorage) Load(containercontract.Runtime, string, sessioncontract.LoadOptions) (sessioncontract.LoadResult, error) {
    return sessioncontract.LoadResult{}, nil
}

func (instance *closeCountingStorage) Save(containercontract.Runtime, string, map[string]any, bound.Duration, sessioncontract.SaveOptions) error {
    return nil
}

func (instance *closeCountingStorage) Delete(containercontract.Runtime, string, sessioncontract.DeleteOptions) error {
    return nil
}

func (instance *closeCountingStorage) Touch(containercontract.Runtime, string, bound.Duration, sessioncontract.TouchOptions) (bool, error) {
    return false, nil
}

func (instance *closeCountingStorage) Shorten(containercontract.Runtime, string, bound.Duration, sessioncontract.ShortenOptions) (bool, error) {
    return false, nil
}

func (instance *closeCountingStorage) Admit(containercontract.Runtime, string, string, sessioncontract.AdmitOptions) (sessioncontract.AdmitResult, error) {
    return sessioncontract.AdmitResult{}, nil
}

func (instance *closeCountingStorage) CloseWithContext(closeContext context.Context) error {
    instance.closeCount++

    return nil
}

func TestManager_ConcurrentSavesDeletesAndRotationsAreRaceFree(t *testing.T) {
    storage := NewInMemoryStorage(InMemoryStorageConfig{CleanupInterval: bound.Of(time.Millisecond)})
    defer storage.CloseWithContext(context.Background())

    manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(time.Minute)})

    seeded := make([]string, 0, 16)
    for index := 0; index < 16; index++ {
        sessionInstance := mustSession(manager.NewSession(sessionRuntime()))
        sessionInstance.Set("index", index)

        if nil != manager.SaveSession(sessionRuntime(), sessionInstance) {
            t.Fatalf("unexpected error seeding session %d", index)
        }

        seeded = append(seeded, sessionInstance.Id())
    }

    var waitGroup sync.WaitGroup

    for index := 0; index < 16; index++ {
        sessionId := seeded[index]

        waitGroup.Add(3)

        go func() {
            defer waitGroup.Done()

            if loaded := mustSession(manager.Session(sessionRuntime(), sessionId)); nil != loaded {
                loaded.Set("touched", true)
                _ = manager.SaveSession(sessionRuntime(), loaded)
            }
        }()

        go func() {
            defer waitGroup.Done()

            _ = manager.DeleteSession(sessionRuntime(), sessionId)
        }()

        go func() {
            defer waitGroup.Done()

            if loaded := mustSession(manager.Session(sessionRuntime(), sessionId)); nil != loaded {
                _, _ = manager.RegenerateSession(sessionRuntime(), loaded)
            }
        }()

        cutContext, cancel := context.WithCancel(context.Background())
        waitGroup.Add(2)

        go func() {
            defer waitGroup.Done()

            _ = manager.DeleteSession(sessionRuntimeUnder(cutContext), sessionId)
            if loaded, _ := manager.Session(sessionRuntimeUnder(cutContext), sessionId); nil != loaded {
                loaded.Set("cut", true)
                _ = manager.SaveSession(sessionRuntimeUnder(cutContext), loaded)
            }
        }()

        go func() {
            defer waitGroup.Done()

            cancel()
        }()
    }

    waitGroup.Wait()

    for _, sessionId := range seeded {
        if true == manager.isTombstoned(sessionId) {
            if loadResult, _ := storage.Load(sessionRuntime(), sessionId, sessioncontract.LoadOptions{}); true == loadResult.Found {
                t.Fatalf("expected a buried id to stay gone, %q is live again", sessionId)
            }
        }
    }
}

func TestInMemoryStorage_CloseConcurrentWithLoadAndSaveIsRaceFree(t *testing.T) {
    storage := NewInMemoryStorage(InMemoryStorageConfig{CleanupInterval: bound.Of(time.Millisecond)})

    var waitGroup sync.WaitGroup

    for index := 0; index < 8; index++ {
        waitGroup.Add(2)

        go func() {
            defer waitGroup.Done()

            _ = storage.Save(sessionRuntime(), "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", map[string]any{"k": "v"}, bound.Of(time.Minute), sessioncontract.SaveOptions{})
        }()

        go func() {
            defer waitGroup.Done()

            _, _ = storage.Load(sessionRuntime(), "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", sessioncontract.LoadOptions{})
        }()
    }

    if nil != storage.CloseWithContext(t.Context()) {
        t.Fatalf("unexpected error closing the storage")
    }

    waitGroup.Wait()

    if _, err := storage.Load(sessionRuntime(), "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", sessioncontract.LoadOptions{}); nil == err {
        t.Fatalf("expected the closed storage to refuse a load")
    }
}

type blockingSaveStorage struct {
    inner       *InMemoryStorage
    enteredSave chan struct{}
    releaseSave chan struct{}
    enterOnce   sync.Once
}

func (instance *blockingSaveStorage) Load(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.LoadOptions) (sessioncontract.LoadResult, error) {
    return instance.inner.Load(runtimeInstance, sessionId, options)
}

func (instance *blockingSaveStorage) Save(runtimeInstance containercontract.Runtime, sessionId string, data map[string]any, ttl bound.Duration, options sessioncontract.SaveOptions) error {
    instance.enterOnce.Do(
        func() {
            close(instance.enteredSave)
            <-instance.releaseSave
        },
    )

    return instance.inner.Save(runtimeInstance, sessionId, data, ttl, options)
}

func (instance *blockingSaveStorage) Delete(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.DeleteOptions) error {
    return instance.inner.Delete(runtimeInstance, sessionId, options)
}

func (instance *blockingSaveStorage) CloseWithContext(closeContext context.Context) error {
    return instance.inner.CloseWithContext(context.Background())
}

func TestManager_ADeleteCannotInterleaveBetweenTheTombstoneCheckAndTheWrite(t *testing.T) {
    inner := NewInMemoryStorage(InMemoryStorageConfig{})
    defer inner.CloseWithContext(context.Background())

    storage := &blockingSaveStorage{
        inner:       inner,
        enteredSave: make(chan struct{}),
        releaseSave: make(chan struct{}),
    }

    manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(time.Minute)})

    sessionInstance := mustSession(manager.NewSession(sessionRuntime()))
    sessionInstance.Set("userId", "u-42")

    sessionId := sessionInstance.Id()

    saveDone := make(chan error, 1)
    go func() {
        saveDone <- manager.SaveSession(sessionRuntime(), sessionInstance)
    }()

    select {
    case <-storage.enteredSave:
    case <-time.After(5 * time.Second):
        t.Fatalf("the save never reached the storage")
    }

    go func() {
        time.Sleep(50 * time.Millisecond)
        close(storage.releaseSave)
    }()

    if nil != manager.DeleteSession(sessionRuntime(), sessionId) {
        t.Fatalf("unexpected error deleting the session")
    }

    <-saveDone

    if loadResult, _ := inner.Load(sessionRuntime(), sessionId, sessioncontract.LoadOptions{}); true == loadResult.Found {
        t.Fatalf("expected the deleted session to stay deleted: a delete interleaved between the tombstone check and the write, and the write resurrected it")
    }
}

type heldSaveStorage struct {
    inner       *InMemoryStorage
    heldId      string
    enteredSave chan string
    releaseSave chan struct{}
}

func (instance *heldSaveStorage) Load(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.LoadOptions) (sessioncontract.LoadResult, error) {
    return instance.inner.Load(runtimeInstance, sessionId, options)
}

func (instance *heldSaveStorage) Save(runtimeInstance containercontract.Runtime, sessionId string, data map[string]any, ttl bound.Duration, options sessioncontract.SaveOptions) error {
    instance.enteredSave <- sessionId

    if sessionId == instance.heldId {
        <-instance.releaseSave
    }

    return instance.inner.Save(runtimeInstance, sessionId, data, ttl, options)
}

func (instance *heldSaveStorage) Delete(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.DeleteOptions) error {
    return instance.inner.Delete(runtimeInstance, sessionId, options)
}

func (instance *heldSaveStorage) CloseWithContext(closeContext context.Context) error {
    return instance.inner.CloseWithContext(context.Background())
}

func TestManager_ASaveDoesNotWaitOnTheSaveOfAnotherSession(t *testing.T) {
    inner := NewInMemoryStorage(InMemoryStorageConfig{})
    defer inner.CloseWithContext(context.Background())

    storage := &heldSaveStorage{
        inner:       inner,
        enteredSave: make(chan string, 4),
        releaseSave: make(chan struct{}),
    }

    manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(time.Minute)})

    heldSession := mustSession(manager.NewSession(sessionRuntime()))
    heldSession.Set("userId", "u-1")

    otherSession := mustSession(manager.NewSession(sessionRuntime()))
    for attempt := 0; manager.sessionStripeOf(heldSession.Id()) == manager.sessionStripeOf(otherSession.Id()); attempt++ {
        if 64 < attempt {
            t.Fatalf("could not mint two session ids on different locks")
        }

        otherSession = mustSession(manager.NewSession(sessionRuntime()))
    }
    otherSession.Set("userId", "u-2")

    storage.heldId = heldSession.Id()

    heldDone := make(chan error, 1)
    go func() {
        heldDone <- manager.SaveSession(sessionRuntime(), heldSession)
    }()

    select {
    case arrived := <-storage.enteredSave:
        if heldSession.Id() != arrived {
            t.Fatalf("expected the held save to reach the storage first, got %q", arrived)
        }
    case <-time.After(5 * time.Second):
        t.Fatalf("the held save never reached the storage")
    }

    otherDone := make(chan error, 1)
    go func() {
        otherDone <- manager.SaveSession(sessionRuntime(), otherSession)
    }()

    select {
    case saveErr := <-otherDone:
        if nil != saveErr {
            t.Fatalf("unexpected error saving the unrelated session: %v", saveErr)
        }
    case <-time.After(5 * time.Second):
        close(storage.releaseSave)
        t.Fatalf("an unrelated session waited on a save that was still inside the storage")
    }

    close(storage.releaseSave)

    if saveErr := <-heldDone; nil != saveErr {
        t.Fatalf("unexpected error saving the held session: %v", saveErr)
    }
}

func TestManager_TheBurialPruningStopsAtTheFirstLivingTombstone(t *testing.T) {
    manager := NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{Ttl: bound.Of(time.Minute)})

    lapsedId := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
    livingId := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
    freshId := "cccccccccccccccccccccccccccccccc"

    manager.buryTombstoneAt(lapsedId, time.Now().Add(-managerTombstoneRetentionRule.Default-time.Minute))
    manager.buryTombstoneAt(livingId, time.Now().Add(-time.Minute))

    manager.buryTombstone(freshId)

    if true == manager.isTombstoned(lapsedId) {
        t.Fatalf("expected the lapsed tombstone to be gone")
    }

    if false == manager.isTombstoned(livingId) {
        t.Fatalf("expected the tombstone still inside the window to be held")
    }

    if false == manager.isTombstoned(freshId) {
        t.Fatalf("expected the fresh tombstone to be held")
    }

    manager.tombstoneMutex.Lock()
    entryCount := len(manager.deletedAtById)
    queuedCount := len(manager.buriedInOrder)
    manager.tombstoneMutex.Unlock()

    if 2 != entryCount {
        t.Fatalf("expected two tombstones to remain, got %d", entryCount)
    }

    if 2 != queuedCount {
        t.Fatalf("expected the lapsed burial to leave the queue, got %d queued", queuedCount)
    }
}

func TestManager_AReburiedTombstoneSurvivesThePruningOfItsEarlierBurial(t *testing.T) {
    manager := NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{Ttl: bound.Of(time.Minute)})

    reburiedId := "dddddddddddddddddddddddddddddddd"
    freshId := "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"

    now := time.Now()

    manager.buryTombstoneAt(reburiedId, now.Add(-managerTombstoneRetentionRule.Default-time.Minute))
    manager.buryTombstoneAt(reburiedId, now.Add(-managerTombstoneRetentionRule.Default+time.Minute))

    manager.buryTombstoneAt(freshId, now)

    if false == manager.isTombstoned(reburiedId) {
        t.Fatalf("expected the re-burial to keep refusing write-backs after its earlier burial lapsed")
    }
}

func TestNewManager_ATombstoneRetentionBelowOneSecondOrUnlimitedIsRefusedByName(t *testing.T) {
    for _, refusedRetention := range []time.Duration{0, -time.Second, time.Second - time.Nanosecond} {
        assertSessionFieldPanic(t, "the limit is below its minimum", "ManagerConfig.TombstoneRetention", func() {
            _ = NewManager(&nilMapStorage{}, ManagerConfig{TombstoneRetention: bound.Of(refusedRetention)})
        })
    }

    assertSessionFieldPanic(t, "the limit does not admit unlimited", "ManagerConfig.TombstoneRetention", func() {
        _ = NewManager(&nilMapStorage{}, ManagerConfig{TombstoneRetention: bound.UnlimitedDuration()})
    })
}

func TestNewManager_AnAbsentTombstoneRetentionIsFiveMinutes(t *testing.T) {
    manager := NewManager(&nilMapStorage{}, ManagerConfig{})
    if 5*time.Minute != manager.tombstoneRetention {
        t.Fatalf("expected an absent retention to be 5m, got %s", manager.tombstoneRetention)
    }
}

func TestNewManager_ATombstoneRetentionSizesTheRefusalWindow(t *testing.T) {
    manager := NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{Ttl: bound.Of(time.Minute), TombstoneRetention: bound.Of(time.Hour)})

    buriedId := "dddddddddddddddddddddddddddddddd"

    manager.buryTombstoneAt(buriedId, time.Now().Add(-managerTombstoneRetentionRule.Default-time.Minute))

    if false == manager.isTombstoned(buriedId) {
        t.Fatalf("expected a burial older than the default window to still refuse under the sized one")
    }

    manager.buryTombstoneAt(buriedId, time.Now().Add(-time.Hour-time.Minute))

    if true == manager.isTombstoned(buriedId) {
        t.Fatalf("expected a burial older than the sized window to have lapsed")
    }
}

type snapshotClearedSession struct {
    foreignIdSession
}

func (instance *snapshotClearedSession) Id() string { return "1234567890abcdef1234567890abcdef" }

func (instance *snapshotClearedSession) Snapshot() (map[string]any, bool, bool) {
    return map[string]any{}, true, true
}

func TestSaveSession_TheBranchDecisionFollowsTheSnapshotNotTheAccessors(t *testing.T) {
    storage := NewInMemoryStorage(InMemoryStorageConfig{})
    manager := NewManager(storage, ManagerConfig{Ttl: bound.UnlimitedDuration(), OwnsStorage: true})
    defer func() { _ = manager.CloseWithContext(context.Background()) }()

    sessionInstance := &snapshotClearedSession{}
    sessionInstance.modified = true
    sessionInstance.cleared = false

    if saveErr := manager.SaveSession(sessionRuntime(), sessionInstance); nil != saveErr {
        t.Fatalf("expected the delete branch to answer nil, got %v", saveErr)
    }

    if loadResult, _ := storage.Load(sessionRuntime(), sessionInstance.Id(), sessioncontract.LoadOptions{}); true == loadResult.Found {
        t.Fatalf("expected the snapshot's cleared flag to have taken the delete branch")
    }
}

func TestManager_SaveSession_RefusalNamesTheSessionByAOneWayReferenceNotTheRawId(t *testing.T) {
    manager := NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{Ttl: bound.Of(time.Minute)})

    rawId := "not-a-valid-session-id"

    err := manager.SaveSession(sessionRuntime(), &foreignIdSession{id: rawId, modified: true})
    if nil == err {
        t.Fatalf("expected the malformed id to be refused")
    }

    contextProvider, ok := err.(*exception.Error)
    if false == ok {
        t.Fatalf("expected a melody error carrying context, got %T", err)
    }

    sessionReference := contextProvider.Context()["sessionReference"]

    if rawId == sessionReference {
        t.Fatalf("the raw session id must not travel in the refusal context, got %v", sessionReference)
    }

    if sessionIdLogReference(rawId) != sessionReference {
        t.Fatalf("expected the truncated digest of the id, got %v", sessionReference)
    }

    reference, ok := sessionReference.(string)
    if false == ok || 16 != len(reference) {
        t.Fatalf("expected a sixteen character reference, got %v", sessionReference)
    }
}

func TestNewManager_TheRetentionWindowRefusesUpToItsBoundaryButNotAtIt(t *testing.T) {
    frozenClock := clock.NewFrozenClock(time.Date(2020, time.March, 1, 12, 0, 0, 0, time.UTC))

    manager := NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{Ttl: bound.Of(time.Minute), TombstoneRetention: bound.Of(time.Hour), Clock: frozenClock})
    defer func() { _ = manager.CloseWithContext(context.Background()) }()

    buriedId := "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"

    manager.buryTombstone(buriedId)

    frozenClock.Advance(time.Hour - time.Nanosecond)

    if false == manager.isTombstoned(buriedId) {
        t.Fatalf("expected a burial one nanosecond inside the window to still refuse the write-back")
    }

    frozenClock.Advance(time.Nanosecond)

    if true == manager.isTombstoned(buriedId) {
        t.Fatalf("expected the burial to have lapsed at the instant the window names, which the comparison excludes")
    }
}

func TestNewManager_ANilClockIsTheSystemClock(t *testing.T) {
    manager := NewManager(&nilMapStorage{}, ManagerConfig{})
    if _, isSystemClock := manager.clock.(*clock.SystemClock); false == isSystemClock {
        t.Fatalf("expected a nil clock to be the system clock, got %T", manager.clock)
    }
}

func TestManager_SaveSession_NamesARotationApartFromADeletion(t *testing.T) {
    manager := NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{Ttl: bound.Of(30 * time.Minute)})

    rotatedAway := mustSession(manager.NewSession(sessionRuntime()))
    rotatedAway.Set("userId", "u-1")
    if saveErr := manager.SaveSession(sessionRuntime(), rotatedAway); nil != saveErr {
        t.Fatalf("unexpected error: %v", saveErr)
    }

    rotatedAwayId := rotatedAway.Id()

    if _, regenerateErr := manager.RegenerateSession(sessionRuntime(), rotatedAway); nil != regenerateErr {
        t.Fatalf("unexpected error: %v", regenerateErr)
    }

    rotationRefusal := manager.SaveSession(sessionRuntime(), &Session{id: rotatedAwayId, values: map[string]any{}, modified: true})
    if false == errors.Is(rotationRefusal, ErrSessionRotated) {
        t.Fatalf("expected the refusal of a rotated-away id to carry ErrSessionRotated, got %v", rotationRefusal)
    }

    if false == errors.Is(rotationRefusal, ErrSessionDeleted) {
        t.Fatalf("expected the refusal of a rotated-away id to carry ErrSessionDeleted beside it, got %v", rotationRefusal)
    }

    deleted := mustSession(manager.NewSession(sessionRuntime()))
    deleted.Set("userId", "u-2")
    if saveErr := manager.SaveSession(sessionRuntime(), deleted); nil != saveErr {
        t.Fatalf("unexpected error: %v", saveErr)
    }

    deletedId := deleted.Id()

    if deleteErr := manager.DeleteSession(sessionRuntime(), deletedId); nil != deleteErr {
        t.Fatalf("unexpected error: %v", deleteErr)
    }

    deletionRefusal := manager.SaveSession(sessionRuntime(), &Session{id: deletedId, values: map[string]any{}, modified: true})
    if false == errors.Is(deletionRefusal, ErrSessionDeleted) {
        t.Fatalf("expected the refusal of a deleted id to carry ErrSessionDeleted, got %v", deletionRefusal)
    }

    if true == errors.Is(deletionRefusal, ErrSessionRotated) {
        t.Fatalf("expected the refusal of a deleted id NOT to read as a rotation")
    }
}

type removingFailingStorage struct {
    inner *InMemoryStorage
}

func (instance *removingFailingStorage) Load(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.LoadOptions) (sessioncontract.LoadResult, error) {
    return instance.inner.Load(runtimeInstance, sessionId, options)
}

func (instance *removingFailingStorage) Save(runtimeInstance containercontract.Runtime, sessionId string, data map[string]any, ttl bound.Duration, options sessioncontract.SaveOptions) error {
    return instance.inner.Save(runtimeInstance, sessionId, data, ttl, options)
}

func (instance *removingFailingStorage) Delete(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.DeleteOptions) error {
    _ = instance.inner.Delete(runtimeInstance, sessionId, options)

    return exception.NewError("the probe storage removed the entry and failed to flush", nil, nil)
}

func (instance *removingFailingStorage) CloseWithContext(closeContext context.Context) error {
    return instance.inner.CloseWithContext(context.Background())
}

type keepingFailingStorage struct {
    inner     *InMemoryStorage
    loadFails bool
}

func (instance *keepingFailingStorage) Load(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.LoadOptions) (sessioncontract.LoadResult, error) {
    if true == instance.loadFails {
        return sessioncontract.LoadResult{}, exception.NewError("the probe storage cannot read", nil, nil)
    }

    return instance.inner.Load(runtimeInstance, sessionId, options)
}

func (instance *keepingFailingStorage) Save(runtimeInstance containercontract.Runtime, sessionId string, data map[string]any, ttl bound.Duration, options sessioncontract.SaveOptions) error {
    return instance.inner.Save(runtimeInstance, sessionId, data, ttl, options)
}

func (instance *keepingFailingStorage) Delete(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.DeleteOptions) error {
    return exception.NewError("the probe storage refuses to delete", nil, nil)
}

func (instance *keepingFailingStorage) CloseWithContext(closeContext context.Context) error {
    return instance.inner.CloseWithContext(context.Background())
}

func tombstoneCountOf(manager *Manager) int {
    manager.tombstoneMutex.Lock()
    defer manager.tombstoneMutex.Unlock()

    return len(manager.deletedAtById)
}

func seededSessionOf(t *testing.T, manager *Manager) sessioncontract.Session {
    t.Helper()

    seeded := mustSession(manager.NewSession(sessionRuntime()))
    seeded.Set("userId", "u-7")

    if saveErr := manager.SaveSession(sessionRuntime(), seeded); nil != saveErr {
        t.Fatalf("unexpected error seeding the session: %v", saveErr)
    }

    return seeded
}

func TestManager_RegenerateSession_RefusesAnIdALogoutBuried(t *testing.T) {
    storage := NewInMemoryStorage(InMemoryStorageConfig{})
    manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(time.Minute)})

    seeded := seededSessionOf(t, manager)
    loadedBeforeTheLogout := mustSession(manager.Session(sessionRuntime(), seeded.Id()))

    if deleteErr := manager.DeleteSession(sessionRuntime(), seeded.Id()); nil != deleteErr {
        t.Fatalf("unexpected error on the logout: %v", deleteErr)
    }

    rotated, rotateErr := manager.RegenerateSession(sessionRuntime(), loadedBeforeTheLogout)
    if nil == rotateErr {
        t.Fatalf("expected the rotation of a buried id to be refused, got the fresh id %q", rotated.Id())
    }

    if nil != rotated {
        t.Fatalf("expected no rotated session for a buried id")
    }

    if false == errors.Is(rotateErr, ErrSessionDeleted) {
        t.Fatalf("expected the refusal to carry ErrSessionDeleted, got %v", rotateErr)
    }

    if true == errors.Is(rotateErr, ErrSessionRotated) {
        t.Fatalf("expected a logout's refusal not to read as a rotation, got %v", rotateErr)
    }
}

func TestManager_RegenerateSession_RefusesTheSecondRotationOfOneId(t *testing.T) {
    manager := NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{Ttl: bound.Of(time.Minute)})

    seeded := seededSessionOf(t, manager)
    firstCopy := mustSession(manager.Session(sessionRuntime(), seeded.Id()))
    secondCopy := mustSession(manager.Session(sessionRuntime(), seeded.Id()))

    if _, rotateErr := manager.RegenerateSession(sessionRuntime(), firstCopy); nil != rotateErr {
        t.Fatalf("unexpected error on the first rotation: %v", rotateErr)
    }

    rotated, rotateErr := manager.RegenerateSession(sessionRuntime(), secondCopy)
    if nil == rotateErr {
        t.Fatalf("expected the second rotation of one id to be refused, got the fresh id %q", rotated.Id())
    }

    if false == errors.Is(rotateErr, ErrSessionDeleted) || false == errors.Is(rotateErr, ErrSessionRotated) {
        t.Fatalf("expected the refusal to carry ErrSessionDeleted and ErrSessionRotated, got %v", rotateErr)
    }
}

func TestManager_RegenerateSession_BuriesAnEntryTheStorageRemovedBeforeFailingAsRotated(t *testing.T) {
    manager := NewManager(&removingFailingStorage{inner: NewInMemoryStorage(InMemoryStorageConfig{})}, ManagerConfig{Ttl: bound.Of(time.Minute)})

    loaded := mustSession(manager.Session(sessionRuntime(), seededSessionOf(t, manager).Id()))

    if _, rotateErr := manager.RegenerateSession(sessionRuntime(), loaded); nil == rotateErr || true == errors.Is(rotateErr, ErrSessionDeleted) {
        t.Fatalf("expected the storage's own failure, got %v", rotateErr)
    }

    loaded.Set("cart", 1)

    if saveErr := manager.SaveSession(sessionRuntime(), loaded); false == errors.Is(saveErr, ErrSessionRotated) {
        t.Fatalf("expected the retired id refused as rotated, got %v", saveErr)
    }
}

func TestManager_DeleteSession_BuriesAnEntryTheStorageRemovedBeforeFailing(t *testing.T) {
    storage := &removingFailingStorage{inner: NewInMemoryStorage(InMemoryStorageConfig{})}
    manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(time.Minute)})

    seeded := seededSessionOf(t, manager)
    inFlight := mustSession(manager.Session(sessionRuntime(), seeded.Id()))

    if deleteErr := manager.DeleteSession(sessionRuntime(), seeded.Id()); nil == deleteErr {
        t.Fatalf("expected the storage's failure to reach the caller")
    }

    inFlight.Set("lastSeen", "now")

    saveErr := manager.SaveSession(sessionRuntime(), inFlight)
    if false == errors.Is(saveErr, ErrSessionDeleted) {
        t.Fatalf("expected the write-back of a removed entry to be refused with ErrSessionDeleted, got %v", saveErr)
    }

    if loadResult, _ := storage.inner.Load(sessionRuntime(), seeded.Id(), sessioncontract.LoadOptions{}); true == loadResult.Found {
        t.Fatalf("expected the removed entry to stay removed")
    }
}

func TestManager_DeleteSession_LeavesAnEntryTheStorageKeptUnburied(t *testing.T) {
    storage := &keepingFailingStorage{inner: NewInMemoryStorage(InMemoryStorageConfig{})}
    manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(time.Minute)})

    seeded := seededSessionOf(t, manager)

    if deleteErr := manager.DeleteSession(sessionRuntime(), seeded.Id()); nil == deleteErr {
        t.Fatalf("expected the storage's refusal to reach the caller")
    }

    seeded.Set("lastSeen", "now")

    if saveErr := manager.SaveSession(sessionRuntime(), seeded); nil != saveErr {
        t.Fatalf("expected a session whose entry is still held to stay saveable, got %v", saveErr)
    }

    if 0 != tombstoneCountOf(manager) {
        t.Fatalf("expected no tombstone over a kept entry")
    }
}

func TestManager_DeleteSession_LeavesAnEntryItCannotReReadUnburied(t *testing.T) {
    storage := &keepingFailingStorage{inner: NewInMemoryStorage(InMemoryStorageConfig{})}
    manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(time.Minute)})

    seeded := seededSessionOf(t, manager)

    reads := 0
    readingStorage := &readCountingStorage{inner: storage, onRead: func() {
        reads = reads + 1
        if 1 < reads {
            storage.loadFails = true
        }
    }}
    manager.storage = readingStorage

    if deleteErr := manager.DeleteSession(sessionRuntime(), seeded.Id()); nil == deleteErr {
        t.Fatalf("expected the storage's refusal to reach the caller")
    }

    if 0 != tombstoneCountOf(manager) {
        t.Fatalf("expected no tombstone when the storage cannot say the entry went")
    }
}

type readCountingStorage struct {
    inner  sessioncontract.Storage
    onRead func()
}

func (instance *readCountingStorage) Load(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.LoadOptions) (sessioncontract.LoadResult, error) {
    instance.onRead()

    return instance.inner.Load(runtimeInstance, sessionId, options)
}

func (instance *readCountingStorage) Save(runtimeInstance containercontract.Runtime, sessionId string, data map[string]any, ttl bound.Duration, options sessioncontract.SaveOptions) error {
    return instance.inner.Save(runtimeInstance, sessionId, data, ttl, options)
}

func (instance *readCountingStorage) Delete(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.DeleteOptions) error {
    return instance.inner.Delete(runtimeInstance, sessionId, options)
}

func (instance *readCountingStorage) CloseWithContext(closeContext context.Context) error {
    return instance.inner.CloseWithContext(context.Background())
}

func TestManager_DeleteSession_BuriesAnIdItIsHandedForTheWindow(t *testing.T) {
    manager := NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{Ttl: bound.Of(time.Minute)})

    if deleteErr := manager.DeleteSession(sessionRuntime(), "0123456789abcdef0123456789abcdef"); nil != deleteErr {
        t.Fatalf("unexpected error deleting an absent id: %v", deleteErr)
    }

    if 1 != tombstoneCountOf(manager) {
        t.Fatalf("expected one record for the id the delete was handed, got %d", tombstoneCountOf(manager))
    }
}

func TestManager_ALogoutOfAnEntryThatVanishedUnderneathStillBuriesIt(t *testing.T) {
    storage := NewInMemoryStorage(InMemoryStorageConfig{})
    manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(time.Minute)})

    seeded := seededSessionOf(t, manager)
    inFlight := mustSession(manager.Session(sessionRuntime(), seeded.Id()))

    if deleteErr := storage.Delete(sessionRuntime(), seeded.Id(), sessioncontract.DeleteOptions{}); nil != deleteErr {
        t.Fatalf("unexpected error evicting the entry: %v", deleteErr)
    }

    if deleteErr := manager.DeleteSession(sessionRuntime(), seeded.Id()); nil != deleteErr {
        t.Fatalf("unexpected error on the logout: %v", deleteErr)
    }

    inFlight.Set("lastSeen", "now")

    if saveErr := manager.SaveSession(sessionRuntime(), inFlight); false == errors.Is(saveErr, ErrSessionDeleted) {
        t.Fatalf("expected the write-back of the ended session refused with ErrSessionDeleted, got %v", saveErr)
    }

    if nil != mustSession(manager.Session(sessionRuntime(), seeded.Id())) {
        t.Fatalf("expected the ended session to stay absent from the storage")
    }
}

type deleteCountingStorage struct {
    inner   *InMemoryStorage
    deletes int
}

func (instance *deleteCountingStorage) Load(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.LoadOptions) (sessioncontract.LoadResult, error) {
    return instance.inner.Load(runtimeInstance, sessionId, options)
}

func (instance *deleteCountingStorage) Save(runtimeInstance containercontract.Runtime, sessionId string, data map[string]any, ttl bound.Duration, options sessioncontract.SaveOptions) error {
    return instance.inner.Save(runtimeInstance, sessionId, data, ttl, options)
}

func (instance *deleteCountingStorage) Delete(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.DeleteOptions) error {
    instance.deletes++

    return instance.inner.Delete(runtimeInstance, sessionId, options)
}

func (instance *deleteCountingStorage) CloseWithContext(closeContext context.Context) error {
    return instance.inner.CloseWithContext(context.Background())
}

func TestManager_ARotationOfAMintedSessionLeavesNoRecord(t *testing.T) {
    storage := &deleteCountingStorage{inner: NewInMemoryStorage(InMemoryStorageConfig{})}
    manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(time.Minute)})

    minted := mustSession(manager.NewSession(sessionRuntime()))
    minted.Set("userId", "u-1")

    rotated, rotateErr := manager.RegenerateSession(sessionRuntime(), minted)
    if nil != rotateErr {
        t.Fatalf("unexpected error rotating a fresh session: %v", rotateErr)
    }

    if minted.Id() == rotated.Id() || "u-1" != rotated.String("userId") {
        t.Fatalf("expected a fresh id carrying the values, got %q", rotated.Id())
    }

    if _, rotateErr := manager.RegenerateSession(sessionRuntime(), rotated); nil != rotateErr {
        t.Fatalf("unexpected error rotating the rotated session again: %v", rotateErr)
    }

    if 0 != storage.deletes || 0 != tombstoneCountOf(manager) {
        t.Fatalf("expected no removal and no record for a minted id, got %d removals and %d records", storage.deletes, tombstoneCountOf(manager))
    }
}

func TestManager_ASaveOfAClearedMintedSessionLeavesNoRecord(t *testing.T) {
    storage := &deleteCountingStorage{inner: NewInMemoryStorage(InMemoryStorageConfig{})}
    manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(time.Minute)})

    original := mustSession(manager.NewSession(sessionRuntime()))
    original.Set("userId", "u-1")

    if _, rotateErr := manager.RegenerateSession(sessionRuntime(), original); nil != rotateErr {
        t.Fatalf("unexpected error rotating a fresh session: %v", rotateErr)
    }

    if saveErr := manager.SaveSession(sessionRuntime(), original); nil != saveErr {
        t.Fatalf("unexpected error saving the rotated-away original: %v", saveErr)
    }

    cleared := mustSession(manager.NewSession(sessionRuntime()))
    cleared.Clear()

    if saveErr := manager.SaveSession(sessionRuntime(), cleared); nil != saveErr {
        t.Fatalf("unexpected error saving a cleared fresh session: %v", saveErr)
    }

    if 0 != storage.deletes || 0 != tombstoneCountOf(manager) {
        t.Fatalf("expected no removal and no record for a cleared minted id, got %d removals and %d records", storage.deletes, tombstoneCountOf(manager))
    }

    stored := mustSession(manager.NewSession(sessionRuntime()))
    stored.Set("userId", "u-2")
    if saveErr := manager.SaveSession(sessionRuntime(), stored); nil != saveErr {
        t.Fatalf("unexpected error saving: %v", saveErr)
    }

    stored.Clear()
    if saveErr := manager.SaveSession(sessionRuntime(), stored); nil != saveErr {
        t.Fatalf("unexpected error saving the cleared stored session: %v", saveErr)
    }

    if 1 != storage.deletes || 1 != tombstoneCountOf(manager) {
        t.Fatalf("expected the stored id removed and buried, got %d removals and %d records", storage.deletes, tombstoneCountOf(manager))
    }
}

func TestManager_ARotationOfASavedSessionBuriesTheRetiredId(t *testing.T) {
    storage := &deleteCountingStorage{inner: NewInMemoryStorage(InMemoryStorageConfig{})}
    manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(time.Minute)})

    saved := mustSession(manager.NewSession(sessionRuntime()))
    saved.Set("userId", "u-1")

    if saveErr := manager.SaveSession(sessionRuntime(), saved); nil != saveErr {
        t.Fatalf("unexpected error saving: %v", saveErr)
    }

    if _, rotateErr := manager.RegenerateSession(sessionRuntime(), saved); nil != rotateErr {
        t.Fatalf("unexpected error rotating: %v", rotateErr)
    }

    if 1 != storage.deletes || 1 != tombstoneCountOf(manager) {
        t.Fatalf("expected the retired id removed and buried, got %d removals and %d records", storage.deletes, tombstoneCountOf(manager))
    }
}

func TestManager_ARotationOfALoadedSessionBuriesTheRetiredId(t *testing.T) {
    manager := NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{Ttl: bound.Of(time.Minute)})

    seeded := seededSessionOf(t, manager)
    loaded := mustSession(manager.Session(sessionRuntime(), seeded.Id()))

    if _, rotateErr := manager.RegenerateSession(sessionRuntime(), loaded); nil != rotateErr {
        t.Fatalf("unexpected error rotating: %v", rotateErr)
    }

    if 1 != tombstoneCountOf(manager) || nil != mustSession(manager.Session(sessionRuntime(), seeded.Id())) {
        t.Fatalf("expected the retired id removed and buried, got %d records", tombstoneCountOf(manager))
    }
}

func TestManager_ALapsedRotationBurialLeavesNoRotationMarkBehind(t *testing.T) {
    manager := NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{Ttl: bound.Of(time.Minute)})

    rotatedId := "cccccccccccccccccccccccccccccccc"
    manager.buryRotationTombstoneAt(rotatedId, time.Now().Add(-managerTombstoneRetentionRule.Default-time.Minute))

    manager.buryTombstone("dddddddddddddddddddddddddddddddd")

    manager.tombstoneMutex.Lock()
    markCount := len(manager.rotatedAwayIds)
    manager.tombstoneMutex.Unlock()

    if 0 != markCount {
        t.Fatalf("expected the rotation mark pruned with its lapsed burial, got %d marks", markCount)
    }
}

func TestManager_SaveSession_AnIdDeletedAfterItsRotationReadsAsDeleted(t *testing.T) {
    manager := NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{Ttl: bound.Of(30 * time.Minute)})

    sessionId := "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
    manager.buryRotationTombstoneAt(sessionId, time.Now().Add(-time.Second))
    manager.buryTombstoneAt(sessionId, time.Now())

    refusal := manager.SaveSession(sessionRuntime(), &Session{id: sessionId, values: map[string]any{}, modified: true})
    if false == errors.Is(refusal, ErrSessionDeleted) {
        t.Fatalf("expected the refusal to carry ErrSessionDeleted, got %v", refusal)
    }

    if true == errors.Is(refusal, ErrSessionRotated) {
        t.Fatalf("expected the deletion after the rotation to name the deletion, not the rotation")
    }
}

func TestManager_SaveSessionReadsAForeignSessionThroughItsSnapshot(t *testing.T) {
    storage := NewInMemoryStorage(InMemoryStorageConfig{})
    manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(time.Minute)})

    sessionId := mustSession(manager.NewSession(sessionRuntime())).Id()

    foreign := &foreignSession{id: sessionId, values: map[string]any{"user": "ada"}, modified: true}

    saveErr := manager.SaveSession(sessionRuntime(), foreign)
    if nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    loadResult, _ := storage.Load(sessionRuntime(), sessionId, sessioncontract.LoadOptions{})
    exists := loadResult.Found
    storedValues := loadResult.Values
    if false == exists || "ada" != storedValues["user"] {
        t.Fatalf("expected the session's values read through its snapshot to be stored, got %v %t", storedValues, exists)
    }

    foreign.Clear()

    saveErr = manager.SaveSession(sessionRuntime(), foreign)
    if nil != saveErr {
        t.Fatalf("unexpected save error on the cleared session: %v", saveErr)
    }

    if loadResult, _ := storage.Load(sessionRuntime(), sessionId, sessioncontract.LoadOptions{}); true == loadResult.Found {
        t.Fatalf("expected a session cleared through its accessors to be deleted")
    }
}

func TestManager_RegenerateSession_ReturnsTheStorageFailureOfTheIdProbe(t *testing.T) {
    manager := NewManager(&probeFailingStorage{}, ManagerConfig{Ttl: bound.Of(time.Minute)})

    sessionInstance := &Session{
        id:     strings.Repeat("ab", 16),
        values: map[string]any{"a": "b"},
    }

    rotated, err := manager.RegenerateSession(sessionRuntime(), sessionInstance)
    if nil != rotated || nil == err {
        t.Fatalf("expected the probe failure to be returned, got session %v and error %v", rotated, err)
    }

    melodyErr, isMelodyErr := err.(*exception.Error)
    if false == isMelodyErr || "session id could not be minted in regenerate session" != melodyErr.Message() {
        t.Fatalf("expected the refusal to name the door, got %v", err)
    }

    if _, hasReference := melodyErr.Context()["sessionReference"]; false == hasReference {
        t.Fatalf("expected the refusal to carry the session reference, got %v", melodyErr.Context())
    }

    if _, hasRetiredKey := melodyErr.Context()["sessionRef"]; true == hasRetiredKey {
        t.Fatalf("expected the reference under sessionReference only, got %v", melodyErr.Context())
    }

    if false == strings.Contains(err.Error(), "the probe storage is unavailable") && nil == errors.Unwrap(err) {
        t.Fatalf("expected the storage failure to travel as the cause, got %v", err)
    }
}

func TestManager_InvalidIdRefusalsOfRegenerateAndDeleteCarryTheReference(t *testing.T) {
    manager := NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{Ttl: bound.Of(time.Minute)})

    _, regenerateErr := manager.RegenerateSession(sessionRuntime(), &Session{id: "not-a-valid-hex-id", values: map[string]any{}})
    deleteErr := manager.DeleteSession(sessionRuntime(), "not-a-valid-hex-id")

    for name, err := range map[string]error{"regenerate": regenerateErr, "delete": deleteErr} {
        melodyErr, isMelodyErr := err.(*exception.Error)
        if false == isMelodyErr {
            t.Fatalf("%s: expected an exception error, got %v", name, err)
        }

        if _, hasReference := melodyErr.Context()["sessionReference"]; false == hasReference {
            t.Fatalf("%s: expected the refusal to carry the session reference, got %v", name, melodyErr.Context())
        }
    }
}

func TestManager_RegenerateSessionAnswersAStorageOutageMarked(t *testing.T) {
    probeManager := NewManager(&probeFailingStorage{}, ManagerConfig{Ttl: bound.Of(time.Minute)})

    _, probeErr := probeManager.RegenerateSession(sessionRuntime(), &Session{id: "0123456789abcdef0123456789abcdef", values: map[string]any{}})
    assertMarkedStorageError(t, probeErr, errProbeStorageUnavailable)

    writeManager := NewManager(&writeFailingStorage{}, ManagerConfig{Ttl: bound.Of(time.Minute)})

    _, deleteErr := writeManager.RegenerateSession(sessionRuntime(), &Session{id: "0123456789abcdef0123456789abcdef", values: map[string]any{}})
    assertMarkedStorageError(t, deleteErr, errWriteStorageUnavailable)
}

type storageCallCountingStorage struct {
    loadCalls   int
    saveCalls   int
    deleteCalls int
}

func (instance *storageCallCountingStorage) Load(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.LoadOptions) (sessioncontract.LoadResult, error) {
    instance.loadCalls++

    return sessioncontract.LoadResult{}, nil
}

func (instance *storageCallCountingStorage) Save(runtimeInstance containercontract.Runtime, sessionId string, data map[string]any, ttl bound.Duration, options sessioncontract.SaveOptions) error {
    instance.saveCalls++

    return nil
}

func (instance *storageCallCountingStorage) Delete(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.DeleteOptions) error {
    instance.deleteCalls++

    return nil
}

func (instance *storageCallCountingStorage) CloseWithContext(closeContext context.Context) error {
    return nil
}

func requireUnavailableSessionRefusal(t *testing.T, refusalErr error, cause error) {
    t.Helper()

    if nil == refusalErr || false == exception.ChainIs(refusalErr, ErrSessionUnavailable) || false == exception.ChainIs(refusalErr, cause) {
        t.Fatalf("expected the refusal to carry ErrSessionUnavailable and the outage, got %v", refusalErr)
    }

    if false == exception.IsInfrastructureFailure(refusalErr) {
        t.Fatalf("expected the refusal marked as an infrastructure failure, got %v", refusalErr)
    }
}

func TestManager_SaveSessionRefusesAnUnavailableSession(t *testing.T) {
    storage := &storageCallCountingStorage{}
    manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(time.Hour)})

    cause := errors.New("session store is down")
    unavailable := NewUnavailableSession(cause)
    unavailable.Set("cart", "one line")

    requireUnavailableSessionRefusal(t, manager.SaveSession(sessionRuntime(), unavailable), cause)

    unavailable.Clear()
    requireUnavailableSessionRefusal(t, manager.SaveSession(sessionRuntime(), unavailable), cause)

    if 0 != storage.saveCalls || 0 != storage.deleteCalls || 0 != storage.loadCalls {
        t.Fatalf("expected no storage call, got load=%d save=%d delete=%d", storage.loadCalls, storage.saveCalls, storage.deleteCalls)
    }
}

func TestManager_RegenerateSessionRefusesAnUnavailableSession(t *testing.T) {
    storage := &storageCallCountingStorage{}
    manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(time.Hour)})

    cause := errors.New("session store is down")

    rotated, refusalErr := manager.RegenerateSession(sessionRuntime(), NewUnavailableSession(cause))
    if nil != rotated {
        t.Fatalf("expected no rotated session, got %v", rotated)
    }

    requireUnavailableSessionRefusal(t, refusalErr, cause)

    if 0 != storage.loadCalls || 0 != storage.deleteCalls {
        t.Fatalf("expected no probe and no delete, got load=%d delete=%d", storage.loadCalls, storage.deleteCalls)
    }
}

type doneObservingContext struct {
    context.Context
    observeOnce sync.Once
    observed    chan struct{}
}

func newDoneObservingContext(parent context.Context) *doneObservingContext {
    return &doneObservingContext{Context: parent, observed: make(chan struct{})}
}

func (instance *doneObservingContext) Done() <-chan struct{} {
    instance.observeOnce.Do(func() { close(instance.observed) })

    return instance.Context.Done()
}

func awaitSignal(t *testing.T, signal <-chan struct{}, what string) {
    t.Helper()

    select {
    case <-signal:
    case <-time.After(5 * time.Second):
        t.Fatalf("timed out waiting for %s", what)
    }
}

func awaitDoor(t *testing.T, entered <-chan string, door string) {
    t.Helper()

    select {
    case reached := <-entered:
        if door != reached {
            t.Fatalf("expected the storage to be entered at %s, got %s", door, reached)
        }
    case <-time.After(5 * time.Second):
        t.Fatalf("timed out waiting for the storage's %s", door)
    }
}

func awaitError(t *testing.T, result <-chan error) error {
    t.Helper()

    select {
    case err := <-result:
        return err
    case <-time.After(5 * time.Second):
        t.Fatalf("timed out waiting for the door to return")
    }

    return nil
}

func requireContextEnded(t *testing.T, err error, cause error) {
    t.Helper()

    if nil == err || false == exception.ChainIs(err, cause) {
        t.Fatalf("expected an error carrying %v, got %v", cause, err)
    }

    if false == exception.IsInfrastructureFailure(err) || false == exception.AnswersUnavailable(err) {
        t.Fatalf("expected the error marked as an infrastructure failure, got %v", err)
    }
}

func storedTestSession(sessionId string) *Session {
    return &Session{id: sessionId, values: map[string]any{"userId": "u-1"}, modified: true}
}

func TestManager_EveryDoorRefusesAnAbsentRuntime(t *testing.T) {
    storage := &storageCallCountingStorage{}
    manager := NewManager(storage, ManagerConfig{})

    for _, refused := range refusedSessionRuntimes() {
        refusals := []error{}

        _, sessionErr := manager.Session(refused, "malformed")
        refusals = append(refusals, sessionErr)

        _, newErr := manager.NewSession(refused)
        refusals = append(refusals, newErr)

        refusals = append(refusals, manager.SaveSession(refused, nil))
        refusals = append(refusals, manager.DeleteSession(refused, "malformed"))

        _, regenerateErr := manager.RegenerateSession(refused, nil)
        refusals = append(refusals, regenerateErr)

        _, touchErr := manager.TouchSession(refused, nil)
        refusals = append(refusals, touchErr)

        refusals = append(refusals, manager.AdmitSession(refused, nil, "u-1"))

        for index, refusal := range refusals {
            requireErrorMessage(t, refusal, refusedRuntimeMessage)

            if true == exception.IsInfrastructureFailure(refusal) {
                t.Fatalf("expected door %d's refusal unmarked, got %v", index, refusal)
            }
        }
    }

    if 0 != storage.loadCalls+storage.saveCalls+storage.deleteCalls {
        t.Fatalf("expected no storage call, got %d loads, %d saves and %d deletes", storage.loadCalls, storage.saveCalls, storage.deleteCalls)
    }
}

func TestManager_ADoneContextNeverReachesTheStorage(t *testing.T) {
    storage := &storageCallCountingStorage{}
    manager := NewManager(storage, ManagerConfig{})
    sessionId := generateSessionId()

    _, sessionErr := manager.Session(sessionRuntimeUnder(cancelledContext()), sessionId)
    requireContextEnded(t, sessionErr, context.Canceled)

    _, newErr := manager.NewSession(sessionRuntimeUnder(cancelledContext()))
    requireContextEnded(t, newErr, context.Canceled)

    requireContextEnded(t, manager.SaveSession(sessionRuntimeUnder(cancelledContext()), storedTestSession(sessionId)), context.Canceled)

    requireContextEnded(t, manager.DeleteSession(sessionRuntimeUnder(cancelledContext()), sessionId), context.Canceled)

    rotated := storedTestSession(sessionId)
    rotated.modified = false
    _, regenerateErr := manager.RegenerateSession(sessionRuntimeUnder(cancelledContext()), rotated)
    requireContextEnded(t, regenerateErr, context.Canceled)

    if true == rotated.IsCleared() {
        t.Fatalf("expected the session handed to a cut rotation not to be cleared")
    }

    if 0 != storage.loadCalls+storage.saveCalls+storage.deleteCalls {
        t.Fatalf("expected no storage call, got %d loads, %d saves and %d deletes", storage.loadCalls, storage.saveCalls, storage.deleteCalls)
    }
}

func TestManager_TheArgumentsAreJudgedBeforeADoneContext(t *testing.T) {
    storage := &storageCallCountingStorage{}
    manager := NewManager(storage, ManagerConfig{})

    if loaded, loadErr := manager.Session(sessionRuntimeUnder(cancelledContext()), "malformed"); nil != loaded || nil != loadErr {
        t.Fatalf("expected a malformed id to answer nothing, got %v and %v", loaded, loadErr)
    }

    requireErrorMessage(t, manager.SaveSession(sessionRuntimeUnder(cancelledContext()), nil), "session is nil in save session")

    cause := errors.New("session store is down")
    unavailableErr := manager.SaveSession(sessionRuntimeUnder(cancelledContext()), NewUnavailableSession(cause))
    if false == exception.ChainIs(unavailableErr, ErrSessionUnavailable) || true == exception.ChainIs(unavailableErr, context.Canceled) {
        t.Fatalf("expected the unavailable refusal, got %v", unavailableErr)
    }

    requireErrorMessage(t, manager.DeleteSession(sessionRuntimeUnder(cancelledContext()), "malformed"), "session id is invalid in delete session")

    unmodified := storedTestSession(generateSessionId())
    unmodified.modified = false
    if saveErr := manager.SaveSession(sessionRuntimeUnder(cancelledContext()), unmodified); nil != saveErr {
        t.Fatalf("expected an unmodified session to be a no-op, got %v", saveErr)
    }

    minted := &Session{id: generateSessionId(), values: map[string]any{}, minted: true}
    minted.Clear()
    if saveErr := manager.SaveSession(sessionRuntimeUnder(cancelledContext()), minted); nil != saveErr {
        t.Fatalf("expected a minted cleared session to be a no-op, got %v", saveErr)
    }

    if 0 != storage.loadCalls+storage.saveCalls+storage.deleteCalls {
        t.Fatalf("expected no storage call, got %d loads, %d saves and %d deletes", storage.loadCalls, storage.saveCalls, storage.deleteCalls)
    }
}

type plantedContextKey struct{}

func TestManager_HandsTheStorageTheCallersContext(t *testing.T) {
    storage := newContextRecordingStorage()
    defer storage.CloseWithContext(context.Background())

    manager := NewManager(storage, ManagerConfig{})
    ctx := context.WithValue(context.Background(), plantedContextKey{}, "planted")

    created := mustSession(manager.NewSession(sessionRuntimeUnder(ctx)))
    created.Set("userId", "u-1")
    if saveErr := manager.SaveSession(sessionRuntimeUnder(ctx), created); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    if nil == mustSession(manager.Session(sessionRuntimeUnder(ctx), created.Id())) {
        t.Fatalf("expected the saved session to load")
    }

    if deleteErr := manager.DeleteSession(sessionRuntimeUnder(ctx), created.Id()); nil != deleteErr {
        t.Fatalf("unexpected delete error: %v", deleteErr)
    }

    cleared := mustSession(manager.NewSession(sessionRuntimeUnder(ctx)))
    cleared.Set("userId", "u-2")
    if saveErr := manager.SaveSession(sessionRuntimeUnder(ctx), cleared); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    clearedCopy := mustSession(manager.Session(sessionRuntimeUnder(ctx), cleared.Id()))
    clearedCopy.Clear()
    if saveErr := manager.SaveSession(sessionRuntimeUnder(ctx), clearedCopy); nil != saveErr {
        t.Fatalf("unexpected save error of the cleared session: %v", saveErr)
    }

    if 2 != len(storage.recorded("Delete")) {
        t.Fatalf("expected the cleared session removed through the storage's Delete, got %d deletes", len(storage.recorded("Delete")))
    }

    for _, door := range []string{"Load", "Save", "Delete"} {
        received := storage.recorded(door)
        if 0 == len(received) {
            t.Fatalf("expected the storage's %s to be called", door)
        }

        for _, receivedContext := range received {
            if "planted" != receivedContext.Value(plantedContextKey{}) {
                t.Fatalf("expected the storage's %s to receive the caller's context", door)
            }
        }
    }

    if 2 > len(storage.recorded("Load")) {
        t.Fatalf("expected both the mint probe and the read to reach Load")
    }
}

func TestManager_ALoadBlockedInTheStorageEndsWithItsContext(t *testing.T) {
    storage := newContextBlockingStorage()
    storage.blockLoad = true
    manager := NewManager(storage, ManagerConfig{})

    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    result := make(chan error, 1)
    go func() {
        _, loadErr := manager.Session(sessionRuntimeUnder(ctx), generateSessionId())
        result <- loadErr
    }()

    awaitDoor(t, storage.entered, "Load")
    cancel()

    requireContextEnded(t, awaitError(t, result), context.Canceled)
}

func holdStripeWithAHungSave(t *testing.T, manager *Manager, storage *contextBlockingStorage, sessionId string) func() {
    t.Helper()

    holderContext, releaseHolder := context.WithCancel(context.Background())
    holderDone := make(chan struct{})

    go func() {
        defer close(holderDone)
        _ = manager.SaveSession(sessionRuntimeUnder(holderContext), storedTestSession(sessionId))
    }()

    awaitDoor(t, storage.entered, "Save")

    return func() {
        releaseHolder()
        awaitSignal(t, holderDone, "the holder to leave")
    }
}

func TestManager_AStripeHeldByAHungStorageCutsTheSecondCallerAtItsContext(t *testing.T) {
    storage := newContextBlockingStorage()
    storage.blockSave = true
    manager := NewManager(storage, ManagerConfig{})
    sessionId := generateSessionId()

    release := holdStripeWithAHungSave(t, manager, storage, sessionId)

    waiting, cancel := context.WithCancel(context.Background())
    defer cancel()
    observed := newDoneObservingContext(waiting)

    result := make(chan error, 1)
    go func() {
        result <- manager.DeleteSession(sessionRuntimeUnder(observed), sessionId)
    }()

    awaitSignal(t, observed.observed, "the delete to wait for the stripe")
    cancel()

    cutErr := awaitError(t, result)
    requireContextEnded(t, cutErr, context.Canceled)
    requireErrorMessage(t, cutErr, "the session operation was cut by its context")

    if "DeleteSession" != exception.LogContext(cutErr, exception.LogContextOptions{})["door"] {
        t.Fatalf("expected the cut to name its door, got %v", exception.LogContext(cutErr, exception.LogContextOptions{}))
    }

    release()

    for _, door := range storage.recordedDoors() {
        if "Delete" == door {
            t.Fatalf("expected a cut wait never to reach the storage's Delete")
        }
    }

    if true == manager.isTombstoned(sessionId) {
        t.Fatalf("expected a cut delete to bury nothing")
    }

    storage.blockSave = false
    if saveErr := manager.SaveSession(sessionRuntime(), storedTestSession(sessionId)); nil != saveErr {
        t.Fatalf("expected a fresh copy of the id to save after a cut delete, got %v", saveErr)
    }
}

func TestManager_AStripeHeldByAHungStorageCutsASecondSaveAtItsDeadline(t *testing.T) {
    storage := newContextBlockingStorage()
    storage.blockSave = true
    manager := NewManager(storage, ManagerConfig{})
    sessionId := generateSessionId()

    release := holdStripeWithAHungSave(t, manager, storage, sessionId)
    defer release()

    deadlineContext, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
    defer cancel()

    second := &Session{id: sessionId, values: map[string]any{"userId": "u-2"}, modified: true, minted: true}
    requireContextEnded(t, manager.SaveSession(sessionRuntimeUnder(deadlineContext), second), context.DeadlineExceeded)

    if false == second.isMinted() {
        t.Fatalf("expected a save cut before the storage not to mark the session stored")
    }
}

func TestManager_ACutWaitLeavesTheStripeFree(t *testing.T) {
    storage := newContextBlockingStorage()
    storage.blockSave = true
    manager := NewManager(storage, ManagerConfig{})
    sessionId := generateSessionId()

    release := holdStripeWithAHungSave(t, manager, storage, sessionId)

    waiting, cancel := context.WithCancel(context.Background())
    observed := newDoneObservingContext(waiting)

    result := make(chan error, 1)
    go func() {
        result <- manager.SaveSession(sessionRuntimeUnder(observed), storedTestSession(sessionId))
    }()

    awaitSignal(t, observed.observed, "the save to wait for the stripe")
    cancel()
    requireContextEnded(t, awaitError(t, result), context.Canceled)

    release()

    storage.blockSave = false
    boundedContext, cancelBounded := context.WithTimeout(context.Background(), time.Second)
    defer cancelBounded()

    if saveErr := manager.SaveSession(sessionRuntimeUnder(boundedContext), storedTestSession(sessionId)); nil != saveErr {
        t.Fatalf("expected a third caller to take the stripe at once, got %v", saveErr)
    }
}

type burialProbeStorage struct {
    inner               *InMemoryStorage
    removeThenBlock     bool
    failDelete          bool
    blockArmedLoad      bool
    panicArmedLoad      bool
    armed               atomic.Bool
    deleteEntered       chan struct{}
    mutex               sync.Mutex
    armedLoadContexts   []context.Context
    armedLoadRuntimes   []containercontract.Runtime
    armedLoadErrAtEntry []error
}

func newBurialProbeStorage() *burialProbeStorage {
    return &burialProbeStorage{
        inner:         NewInMemoryStorage(InMemoryStorageConfig{}),
        deleteEntered: make(chan struct{}, 1),
    }
}

func (instance *burialProbeStorage) Load(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.LoadOptions) (sessioncontract.LoadResult, error) {
    ctx := runtimeInstance.Context()
    if true == instance.armed.Load() {
        instance.mutex.Lock()
        instance.armedLoadContexts = append(instance.armedLoadContexts, ctx)
        instance.armedLoadRuntimes = append(instance.armedLoadRuntimes, runtimeInstance)
        instance.armedLoadErrAtEntry = append(instance.armedLoadErrAtEntry, ctx.Err())
        instance.mutex.Unlock()

        if true == instance.panicArmedLoad {
            panic("the burial read panicked")
        }

        if true == instance.blockArmedLoad {
            <-ctx.Done()

            return sessioncontract.LoadResult{}, ctx.Err()
        }
    }

    return instance.inner.Load(runtimeInstance, sessionId, options)
}

func (instance *burialProbeStorage) Save(runtimeInstance containercontract.Runtime, sessionId string, data map[string]any, ttl bound.Duration, options sessioncontract.SaveOptions) error {
    return instance.inner.Save(runtimeInstance, sessionId, data, ttl, options)
}

func (instance *burialProbeStorage) Delete(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.DeleteOptions) error {
    ctx := runtimeInstance.Context()
    instance.deleteEntered <- struct{}{}

    if true == instance.failDelete {
        return errors.New("the removal failed")
    }

    if removeErr := instance.inner.Delete(sessionRuntime(), sessionId, options); nil != removeErr {
        return removeErr
    }

    if true == instance.removeThenBlock {
        <-ctx.Done()

        return ctx.Err()
    }

    return nil
}

func (instance *burialProbeStorage) CloseWithContext(closeContext context.Context) error {
    return instance.inner.CloseWithContext(closeContext)
}

func (instance *burialProbeStorage) recordedLoads() ([]context.Context, []error) {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return append([]context.Context{}, instance.armedLoadContexts...), append([]error{}, instance.armedLoadErrAtEntry...)
}

func seedBurialProbe(t *testing.T, manager *Manager, storage *burialProbeStorage) (string, sessioncontract.Session) {
    t.Helper()

    seeded := mustSession(manager.NewSession(sessionRuntime()))
    seeded.Set("userId", "u-1")
    if saveErr := manager.SaveSession(sessionRuntime(), seeded); nil != saveErr {
        t.Fatalf("unexpected seed error: %v", saveErr)
    }

    copyLoaded := mustSession(manager.Session(sessionRuntime(), seeded.Id()))
    storage.armed.Store(true)

    return seeded.Id(), copyLoaded
}

func TestManager_TheBurialReadOutlivesTheContextThatCutTheRemoval(t *testing.T) {
    storage := newBurialProbeStorage()
    storage.removeThenBlock = true
    manager := NewManager(storage, ManagerConfig{})
    sessionId, copyLoaded := seedBurialProbe(t, manager, storage)

    ctx, cancel := context.WithCancel(context.WithValue(context.Background(), plantedContextKey{}, "planted"))
    defer cancel()

    callerScope := container.NewContainer(container.ContainerConfig{}).NewScope()
    callerRuntime := runtime.NewRequest(ctx, callerScope)

    result := make(chan error, 1)
    go func() {
        result <- manager.DeleteSession(callerRuntime, sessionId)
    }()

    awaitSignal(t, storage.deleteEntered, "the removal")
    cancel()

    requireContextEnded(t, awaitError(t, result), context.Canceled)

    storage.mutex.Lock()
    burialRuntime := storage.armedLoadRuntimes[0]
    storage.mutex.Unlock()
    if callerScope != burialRuntime.Scope() || containercontract.KindRequest != burialRuntime.Kind() {
        t.Fatalf("expected the burial read under the caller's scope and kind, got %s", burialRuntime.Kind())
    }

    received, errorsAtEntry := storage.recordedLoads()
    if 1 != len(received) || nil != errorsAtEntry[0] {
        t.Fatalf("expected one burial read under a live context, got %d reads and %v", len(received), errorsAtEntry)
    }

    if "planted" != received[0].Value(plantedContextKey{}) {
        t.Fatalf("expected the burial read to carry the caller's values")
    }

    copyLoaded.Set("userId", "u-2")
    if saveErr := manager.SaveSession(sessionRuntime(), copyLoaded); false == exception.ChainIs(saveErr, ErrSessionDeleted) {
        t.Fatalf("expected the removed id buried, got %v", saveErr)
    }
}

func TestManager_TheBurialReadContextIsReleasedOnceTheReadAnswers(t *testing.T) {
    storage := newBurialProbeStorage()
    storage.failDelete = true
    manager := NewManager(storage, ManagerConfig{StorageTimeout: bound.Of(time.Hour)})
    sessionId, _ := seedBurialProbe(t, manager, storage)

    if deleteErr := manager.DeleteSession(sessionRuntime(), sessionId); nil == deleteErr {
        t.Fatalf("expected the failed removal to be answered")
    }

    received, _ := storage.recordedLoads()
    if 1 != len(received) {
        t.Fatalf("expected one burial read, got %d", len(received))
    }

    if false == errors.Is(received[0].Err(), context.Canceled) {
        t.Fatalf("expected the burial read's context released, got %v", received[0].Err())
    }
}

func TestManager_TheBurialReadIsBoundedByTheStorageTimeout(t *testing.T) {
    storage := newBurialProbeStorage()
    storage.failDelete = true
    storage.blockArmedLoad = true
    manager := NewManager(storage, ManagerConfig{StorageTimeout: bound.Of(50 * time.Millisecond)})
    sessionId, _ := seedBurialProbe(t, manager, storage)

    start := time.Now()
    result := make(chan error, 1)
    go func() {
        result <- manager.DeleteSession(sessionRuntime(), sessionId)
    }()

    if deleteErr := awaitError(t, result); nil == deleteErr {
        t.Fatalf("expected the failed removal to be answered")
    }

    received, _ := storage.recordedLoads()
    if 1 != len(received) {
        t.Fatalf("expected one burial read, got %d", len(received))
    }

    deadline, hasDeadline := received[0].Deadline()
    if false == hasDeadline {
        t.Fatalf("expected the burial read bounded by a deadline")
    }

    if time.Second < deadline.Sub(start) {
        t.Fatalf("expected the burial read bounded by the configured 50ms, got %s", deadline.Sub(start))
    }

    if true == manager.isTombstoned(sessionId) {
        t.Fatalf("expected a burial read that timed out to leave the id unburied")
    }
}

func TestManager_APanickingBurialReadLeavesNoTimerArmed(t *testing.T) {
    storage := newBurialProbeStorage()
    storage.failDelete = true
    storage.panicArmedLoad = true
    manager := NewManager(storage, ManagerConfig{StorageTimeout: bound.Of(time.Hour)})
    sessionId, _ := seedBurialProbe(t, manager, storage)

    func() {
        defer func() { _ = recover() }()

        _ = manager.DeleteSession(sessionRuntime(), sessionId)
    }()

    received, _ := storage.recordedLoads()
    if 1 != len(received) || false == errors.Is(received[0].Err(), context.Canceled) {
        t.Fatalf("expected the burial read's context released through the panic, got %d reads", len(received))
    }
}

type stripeHeldEndsContext struct {
    context.Context
    stripe chan struct{}
}

func (instance *stripeHeldEndsContext) Err() error {
    if 0 < len(instance.stripe) {
        return context.Canceled
    }

    return nil
}

func TestManager_AContextEndedAsTheStripeIsWonReachesNoStorage(t *testing.T) {
    storage := &storageCallCountingStorage{}
    manager := NewManager(storage, ManagerConfig{})
    sessionId := generateSessionId()
    stripe := manager.sessionStripeOf(sessionId)

    saveErr := manager.SaveSession(sessionRuntimeUnder(&stripeHeldEndsContext{Context: context.Background(), stripe: stripe}), storedTestSession(sessionId))
    requireContextEnded(t, saveErr, context.Canceled)

    if calls := storage.loadCalls + storage.saveCalls + storage.deleteCalls; 0 != calls || 0 != len(stripe) {
        t.Fatalf("expected no storage call and a free stripe, got %d calls and %d held", calls, len(stripe))
    }
}

func TestManager_AnUnlimitedStorageTimeoutGivesTheBurialReadNoDeadline(t *testing.T) {
    storage := newBurialProbeStorage()
    storage.failDelete = true
    manager := NewManager(storage, ManagerConfig{StorageTimeout: bound.UnlimitedDuration()})
    sessionId, _ := seedBurialProbe(t, manager, storage)

    if deleteErr := manager.DeleteSession(sessionRuntime(), sessionId); nil == deleteErr {
        t.Fatalf("expected the failed removal to be answered")
    }

    received, _ := storage.recordedLoads()
    if 1 != len(received) {
        t.Fatalf("expected one burial read, got %d", len(received))
    }

    if _, hasDeadline := received[0].Deadline(); true == hasDeadline {
        t.Fatalf("expected an unlimited bound to give the burial read no deadline")
    }
}

func TestNewManager_PanicsOnAStorageTimeoutBelowTheMinimum(t *testing.T) {
    defer func() {
        recoveredErr, isError := recover().(error)
        if false == isError || "ManagerConfig.StorageTimeout" != exception.LogContext(recoveredErr, exception.LogContextOptions{})["field"] {
            t.Fatalf("expected the refusal to name ManagerConfig.StorageTimeout, got %v", recoveredErr)
        }
    }()

    _ = NewManager(&nilMapStorage{}, ManagerConfig{StorageTimeout: bound.Of(time.Microsecond)})
}

func TestNewManager_DefaultsTheStorageTimeoutToFiveSeconds(t *testing.T) {
    manager := NewManager(&nilMapStorage{}, ManagerConfig{})

    if bound.Of(5*time.Second) != manager.StorageTimeout() || 5*time.Second != DefaultStorageTimeout {
        t.Fatalf("expected the default storage timeout to be 5s, got %s", manager.StorageTimeout())
    }
}

func TestNewManager_AdmitsAnUnlimitedStorageTimeout(t *testing.T) {
    manager := NewManager(&nilMapStorage{}, ManagerConfig{StorageTimeout: bound.UnlimitedDuration()})

    if false == manager.StorageTimeout().IsUnlimited() {
        t.Fatalf("expected an unlimited storage timeout, got %s", manager.StorageTimeout())
    }
}

type declaredBoundManager struct {
    *Manager
    declared bound.Duration
}

func (instance *declaredBoundManager) StorageTimeout() bound.Duration {
    return instance.declared
}

func TestResolveStorageTimeout_JudgesEveryManagerByTheRule(t *testing.T) {
    own := NewManager(&nilMapStorage{}, ManagerConfig{StorageTimeout: bound.Of(2 * time.Second)})
    if resolved, err := ResolveStorageTimeout(own); nil != err || 2*time.Second != resolved.Value {
        t.Fatalf("expected the manager's own bound, got %v and %v", resolved, err)
    }

    absent := &declaredBoundManager{Manager: own}
    if resolved, err := ResolveStorageTimeout(absent); nil != err || DefaultStorageTimeout != resolved.Value {
        t.Fatalf("expected an absent bound to be the default, got %v and %v", resolved, err)
    }

    below := &declaredBoundManager{Manager: own, declared: bound.Of(time.Microsecond)}
    if _, err := ResolveStorageTimeout(below); nil == err || "ManagerConfig.StorageTimeout" != exception.LogContext(err, exception.LogContextOptions{})["field"] {
        t.Fatalf("expected a bound below the minimum refused naming the field, got %v", err)
    }

    unlimited := &declaredBoundManager{Manager: own, declared: bound.UnlimitedDuration()}
    if resolved, err := ResolveStorageTimeout(unlimited); nil != err || false == resolved.Unlimited {
        t.Fatalf("expected unlimited admitted, got %v and %v", resolved, err)
    }

    var nilManager *Manager
    if _, err := ResolveStorageTimeout(nilManager); nil == err {
        t.Fatalf("expected a nil manager refused")
    }
}

type cancellingProbeStorage struct {
    *InMemoryStorage
    cancelAfterLoad atomic.Pointer[context.CancelFunc]
    deleteCalls     atomic.Int32
}

func (instance *cancellingProbeStorage) Load(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.LoadOptions) (sessioncontract.LoadResult, error) {
    loadResult, err := instance.InMemoryStorage.Load(runtimeInstance, sessionId, options)
    exists := loadResult.Found
    data := loadResult.Values

    if cancel := instance.cancelAfterLoad.Swap(nil); nil != cancel {
        (*cancel)()
    }

    return sessioncontract.LoadResult{Values: data, Found: exists}, err
}

func (instance *cancellingProbeStorage) Delete(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.DeleteOptions) error {
    instance.deleteCalls.Add(1)

    return instance.InMemoryStorage.Delete(runtimeInstance, sessionId, options)
}

func TestManager_RegenerateSessionCutBeforeTheRemovalLeavesTheSessionIntact(t *testing.T) {
    storage := &cancellingProbeStorage{InMemoryStorage: NewInMemoryStorage(InMemoryStorageConfig{})}
    manager := NewManager(storage, ManagerConfig{})

    seeded := mustSession(manager.NewSession(sessionRuntime()))
    seeded.Set("userId", "u-1")
    if saveErr := manager.SaveSession(sessionRuntime(), seeded); nil != saveErr {
        t.Fatalf("unexpected seed error: %v", saveErr)
    }

    loaded := mustSession(manager.Session(sessionRuntime(), seeded.Id()))

    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()
    storage.cancelAfterLoad.Store(&cancel)

    _, regenerateErr := manager.RegenerateSession(sessionRuntimeUnder(ctx), loaded)
    requireContextEnded(t, regenerateErr, context.Canceled)

    if true == loaded.IsCleared() {
        t.Fatalf("expected the session of a cut rotation not to be cleared")
    }

    if nil == mustSession(manager.Session(sessionRuntime(), seeded.Id())) {
        t.Fatalf("expected the stored entry to survive a cut rotation")
    }

    if 0 != storage.deleteCalls.Load() || true == manager.isTombstoned(seeded.Id()) {
        t.Fatalf("expected a cut rotation to remove and bury nothing")
    }
}

type scopelessSessionRuntime struct {
    containercontract.Runtime
}

func (instance scopelessSessionRuntime) Context() context.Context {
    return context.Background()
}

func (instance scopelessSessionRuntime) Scope() containercontract.Scope {
    return nil
}

func TestManager_EveryDoorRefusesARuntimeWithoutAScope(t *testing.T) {
    storage := &storageCallCountingStorage{}
    manager := NewManager(storage, ManagerConfig{})
    scopeless := scopelessSessionRuntime{}

    _, sessionErr := manager.Session(scopeless, "malformed")
    _, newErr := manager.NewSession(scopeless)
    _, regenerateErr := manager.RegenerateSession(scopeless, nil)
    _, touchErr := manager.TouchSession(scopeless, nil)

    for _, refusal := range []error{sessionErr, newErr, manager.SaveSession(scopeless, nil), manager.DeleteSession(scopeless, "malformed"), regenerateErr, touchErr, manager.AdmitSession(scopeless, nil, "u-1")} {
        requireErrorMessage(t, refusal, "the runtime carries no scope")
    }

    if 0 != storage.loadCalls+storage.saveCalls+storage.deleteCalls {
        t.Fatalf("expected no storage call under a scopeless runtime")
    }
}

func TestContextEndedError_NamesTheSessionReferenceUnderItsOneKey(t *testing.T) {
    ctx, cancel := context.WithCancel(context.Background())
    cancel()

    endedErr := contextEndedError(ctx, "Manager.SaveSession", "session-123")
    errorContext := exception.FromError(endedErr).Context()

    if sessionIdLogReference("session-123") != errorContext["sessionReference"] {
        t.Fatalf("expected the reference of the session, got %v", errorContext)
    }

    if _, hasRetiredKey := errorContext["sessionRef"]; true == hasRetiredKey {
        t.Fatalf("expected the reference under sessionReference only, got %v", errorContext)
    }

    if _, named := exception.FromError(contextEndedError(ctx, "Manager.SaveSession", "")).Context()["sessionReference"]; true == named {
        t.Fatal("expected no reference without a session id")
    }
}

func (instance *nilMapStorage) Touch(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.TouchOptions) (bool, error) {
    return false, nil
}

func (instance *nilMapStorage) Shorten(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.ShortenOptions) (bool, error) {
    return false, nil
}

func (instance *nilMapStorage) Admit(runtimeInstance containercontract.Runtime, sessionId string, account string, options sessioncontract.AdmitOptions) (sessioncontract.AdmitResult, error) {
    return sessioncontract.AdmitResult{}, nil
}

func (instance *ttlRecordingStorage) Touch(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.TouchOptions) (bool, error) {
    return false, nil
}

func (instance *ttlRecordingStorage) Shorten(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.ShortenOptions) (bool, error) {
    return false, nil
}

func (instance *ttlRecordingStorage) Admit(runtimeInstance containercontract.Runtime, sessionId string, account string, options sessioncontract.AdmitOptions) (sessioncontract.AdmitResult, error) {
    return sessioncontract.AdmitResult{}, nil
}

func (instance *probeFailingStorage) Touch(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.TouchOptions) (bool, error) {
    return false, nil
}

func (instance *probeFailingStorage) Shorten(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.ShortenOptions) (bool, error) {
    return false, nil
}

func (instance *probeFailingStorage) Admit(runtimeInstance containercontract.Runtime, sessionId string, account string, options sessioncontract.AdmitOptions) (sessioncontract.AdmitResult, error) {
    return sessioncontract.AdmitResult{}, nil
}

func (instance *writeFailingStorage) Touch(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.TouchOptions) (bool, error) {
    return false, nil
}

func (instance *writeFailingStorage) Shorten(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.ShortenOptions) (bool, error) {
    return false, nil
}

func (instance *writeFailingStorage) Admit(runtimeInstance containercontract.Runtime, sessionId string, account string, options sessioncontract.AdmitOptions) (sessioncontract.AdmitResult, error) {
    return sessioncontract.AdmitResult{}, nil
}

func (instance *deleteFailingStorage) Touch(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.TouchOptions) (bool, error) {
    return false, nil
}

func (instance *deleteFailingStorage) Shorten(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.ShortenOptions) (bool, error) {
    return false, nil
}

func (instance *deleteFailingStorage) Admit(runtimeInstance containercontract.Runtime, sessionId string, account string, options sessioncontract.AdmitOptions) (sessioncontract.AdmitResult, error) {
    return sessioncontract.AdmitResult{}, nil
}

func (instance *blockingSaveStorage) Touch(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.TouchOptions) (bool, error) {
    return instance.inner.Touch(runtimeInstance, sessionId, ttl, options)
}

func (instance *blockingSaveStorage) Shorten(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.ShortenOptions) (bool, error) {
    return instance.inner.Shorten(runtimeInstance, sessionId, ttl, options)
}

func (instance *blockingSaveStorage) Admit(runtimeInstance containercontract.Runtime, sessionId string, account string, options sessioncontract.AdmitOptions) (sessioncontract.AdmitResult, error) {
    return instance.inner.Admit(runtimeInstance, sessionId, account, options)
}

func (instance *heldSaveStorage) Touch(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.TouchOptions) (bool, error) {
    return instance.inner.Touch(runtimeInstance, sessionId, ttl, options)
}

func (instance *heldSaveStorage) Shorten(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.ShortenOptions) (bool, error) {
    return instance.inner.Shorten(runtimeInstance, sessionId, ttl, options)
}

func (instance *heldSaveStorage) Admit(runtimeInstance containercontract.Runtime, sessionId string, account string, options sessioncontract.AdmitOptions) (sessioncontract.AdmitResult, error) {
    return instance.inner.Admit(runtimeInstance, sessionId, account, options)
}

func (instance *removingFailingStorage) Touch(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.TouchOptions) (bool, error) {
    return instance.inner.Touch(runtimeInstance, sessionId, ttl, options)
}

func (instance *removingFailingStorage) Shorten(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.ShortenOptions) (bool, error) {
    return instance.inner.Shorten(runtimeInstance, sessionId, ttl, options)
}

func (instance *removingFailingStorage) Admit(runtimeInstance containercontract.Runtime, sessionId string, account string, options sessioncontract.AdmitOptions) (sessioncontract.AdmitResult, error) {
    return instance.inner.Admit(runtimeInstance, sessionId, account, options)
}

func (instance *keepingFailingStorage) Touch(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.TouchOptions) (bool, error) {
    return instance.inner.Touch(runtimeInstance, sessionId, ttl, options)
}

func (instance *keepingFailingStorage) Shorten(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.ShortenOptions) (bool, error) {
    return instance.inner.Shorten(runtimeInstance, sessionId, ttl, options)
}

func (instance *keepingFailingStorage) Admit(runtimeInstance containercontract.Runtime, sessionId string, account string, options sessioncontract.AdmitOptions) (sessioncontract.AdmitResult, error) {
    return instance.inner.Admit(runtimeInstance, sessionId, account, options)
}

func (instance *readCountingStorage) Touch(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.TouchOptions) (bool, error) {
    return instance.inner.Touch(runtimeInstance, sessionId, ttl, options)
}

func (instance *readCountingStorage) Shorten(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.ShortenOptions) (bool, error) {
    return instance.inner.Shorten(runtimeInstance, sessionId, ttl, options)
}

func (instance *readCountingStorage) Admit(runtimeInstance containercontract.Runtime, sessionId string, account string, options sessioncontract.AdmitOptions) (sessioncontract.AdmitResult, error) {
    return instance.inner.Admit(runtimeInstance, sessionId, account, options)
}

func (instance *deleteCountingStorage) Touch(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.TouchOptions) (bool, error) {
    return instance.inner.Touch(runtimeInstance, sessionId, ttl, options)
}

func (instance *deleteCountingStorage) Shorten(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.ShortenOptions) (bool, error) {
    return instance.inner.Shorten(runtimeInstance, sessionId, ttl, options)
}

func (instance *deleteCountingStorage) Admit(runtimeInstance containercontract.Runtime, sessionId string, account string, options sessioncontract.AdmitOptions) (sessioncontract.AdmitResult, error) {
    return instance.inner.Admit(runtimeInstance, sessionId, account, options)
}

func (instance *storageCallCountingStorage) Touch(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.TouchOptions) (bool, error) {
    return false, nil
}

func (instance *storageCallCountingStorage) Shorten(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.ShortenOptions) (bool, error) {
    return false, nil
}

func (instance *storageCallCountingStorage) Admit(runtimeInstance containercontract.Runtime, sessionId string, account string, options sessioncontract.AdmitOptions) (sessioncontract.AdmitResult, error) {
    return sessioncontract.AdmitResult{}, nil
}

func (instance *burialProbeStorage) Touch(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.TouchOptions) (bool, error) {
    return instance.inner.Touch(runtimeInstance, sessionId, ttl, options)
}

func (instance *burialProbeStorage) Shorten(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.ShortenOptions) (bool, error) {
    return instance.inner.Shorten(runtimeInstance, sessionId, ttl, options)
}

func (instance *burialProbeStorage) Admit(runtimeInstance containercontract.Runtime, sessionId string, account string, options sessioncontract.AdmitOptions) (sessioncontract.AdmitResult, error) {
    return instance.inner.Admit(runtimeInstance, sessionId, account, options)
}

func (instance *cancellingProbeStorage) Touch(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.TouchOptions) (bool, error) {
    return instance.InMemoryStorage.Touch(runtimeInstance, sessionId, ttl, options)
}

func (instance *cancellingProbeStorage) Admit(runtimeInstance containercontract.Runtime, sessionId string, account string, options sessioncontract.AdmitOptions) (sessioncontract.AdmitResult, error) {
    return instance.InMemoryStorage.Admit(runtimeInstance, sessionId, account, options)
}

func (instance *declaredBoundManager) TouchSession(runtimeInstance containercontract.Runtime, sessionInstance sessioncontract.Session) (bool, error) {
    return instance.Manager.TouchSession(runtimeInstance, sessionInstance)
}

func (instance *declaredBoundManager) SlidingExpiry() bool {
    return instance.Manager.SlidingExpiry()
}

func (instance *declaredBoundManager) AdmitSession(runtimeInstance containercontract.Runtime, sessionInstance sessioncontract.Session, account string) error {
    return instance.Manager.AdmitSession(runtimeInstance, sessionInstance, account)
}

type touchCountingStorage struct {
    *InMemoryStorage
    touchCalls  int64
    touchWrites int64
}

func (instance *touchCountingStorage) Touch(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.TouchOptions) (bool, error) {
    atomic.AddInt64(&instance.touchCalls, 1)

    touched, touchErr := instance.InMemoryStorage.Touch(runtimeInstance, sessionId, ttl, options)
    if true == touched {
        atomic.AddInt64(&instance.touchWrites, 1)
    }

    return touched, touchErr
}

func newSlidingManager(frozenClock *clock.FrozenClock, sliding bool) (*Manager, *touchCountingStorage) {
    storage := &touchCountingStorage{InMemoryStorage: NewInMemoryStorage(InMemoryStorageConfig{Clock: frozenClock})}

    config := ManagerConfig{Ttl: bound.Of(time.Hour), Clock: frozenClock, SlidingExpiry: sliding}
    if true == sliding {
        config.TouchInterval = bound.Of(10 * time.Minute)
    }

    return NewManager(storage, config), storage
}

func storedSession(t *testing.T, manager *Manager) sessioncontract.Session {
    t.Helper()

    minted := mustSession(manager.NewSession(sessionRuntime()))
    minted.Set("userId", "u-1")

    if saveErr := manager.SaveSession(sessionRuntime(), minted); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    return mustSession(manager.Session(sessionRuntime(), minted.Id()))
}

func TestManager_TouchSession_ExtendsAReadOnlySessionPastItsOriginalExpiry(t *testing.T) {
    frozenClock := conformanceClock()
    manager, _ := newSlidingManager(frozenClock, true)

    loaded := storedSession(t, manager)
    frozenClock.Advance(time.Hour - time.Second)

    if _, touchErr := manager.TouchSession(sessionRuntime(), mustSession(manager.Session(sessionRuntime(), loaded.Id()))); nil != touchErr {
        t.Fatalf("unexpected touch error: %v", touchErr)
    }

    frozenClock.Advance(2 * time.Second)

    if stillThere := mustSession(manager.Session(sessionRuntime(), loaded.Id())); nil == stillThere {
        t.Fatal("expected the touched session alive past its original expiry")
    }
}

func TestManager_TouchSession_WithSlidingOffWritesNothing(t *testing.T) {
    frozenClock := conformanceClock()
    manager, storage := newSlidingManager(frozenClock, false)

    loaded := storedSession(t, manager)
    frozenClock.Advance(50 * time.Minute)

    if _, touchErr := manager.TouchSession(sessionRuntime(), loaded); nil != touchErr {
        t.Fatalf("unexpected touch error: %v", touchErr)
    }

    if 0 != atomic.LoadInt64(&storage.touchCalls) {
        t.Fatalf("expected no storage call with sliding off, got %d", storage.touchCalls)
    }
}

func TestManager_TouchSession_WithinTheTouchIntervalWritesNothing(t *testing.T) {
    frozenClock := conformanceClock()
    manager, storage := newSlidingManager(frozenClock, true)

    loaded := storedSession(t, manager)
    frozenClock.Advance(5 * time.Minute)

    if _, touchErr := manager.TouchSession(sessionRuntime(), loaded); nil != touchErr {
        t.Fatalf("unexpected touch error: %v", touchErr)
    }

    if 0 != atomic.LoadInt64(&storage.touchWrites) {
        t.Fatalf("expected no write within the interval, got %d", storage.touchWrites)
    }

    frozenClock.Advance(6 * time.Minute)

    if _, touchErr := manager.TouchSession(sessionRuntime(), loaded); nil != touchErr {
        t.Fatalf("unexpected touch error: %v", touchErr)
    }

    if 1 != atomic.LoadInt64(&storage.touchWrites) {
        t.Fatalf("expected one write past the interval, got %d", storage.touchWrites)
    }
}

func TestManager_TouchSession_SkipsAMintedAModifiedAndAClearedSession(t *testing.T) {
    frozenClock := conformanceClock()
    manager, storage := newSlidingManager(frozenClock, true)

    minted := mustSession(manager.NewSession(sessionRuntime()))
    modified := storedSession(t, manager)
    modified.Set("cart", 1)
    cleared := storedSession(t, manager)
    cleared.Clear()

    for _, sessionInstance := range []sessioncontract.Session{minted, modified, cleared} {
        if _, touchErr := manager.TouchSession(sessionRuntime(), sessionInstance); nil != touchErr {
            t.Fatalf("unexpected touch error: %v", touchErr)
        }
    }

    if 0 != atomic.LoadInt64(&storage.touchCalls) {
        t.Fatalf("expected no storage call, got %d", storage.touchCalls)
    }
}

func TestManager_TouchSession_NeverResurrectsADeletedOrRotatedId(t *testing.T) {
    frozenClock := conformanceClock()
    manager, storage := newSlidingManager(frozenClock, true)

    deleted := storedSession(t, manager)
    heldCopy := mustSession(manager.Session(sessionRuntime(), deleted.Id()))
    if deleteErr := manager.DeleteSession(sessionRuntime(), deleted.Id()); nil != deleteErr {
        t.Fatalf("unexpected delete error: %v", deleteErr)
    }

    rotated := storedSession(t, manager)
    rotatedCopy := mustSession(manager.Session(sessionRuntime(), rotated.Id()))
    if _, rotateErr := manager.RegenerateSession(sessionRuntime(), rotated); nil != rotateErr {
        t.Fatalf("unexpected rotation error: %v", rotateErr)
    }

    frozenClock.Advance(time.Minute)

    for _, heldSession := range []sessioncontract.Session{heldCopy, rotatedCopy} {
        if _, touchErr := manager.TouchSession(sessionRuntime(), heldSession); nil != touchErr {
            t.Fatalf("unexpected touch error: %v", touchErr)
        }

        if loadResult, _ := storage.Load(sessionRuntime(), heldSession.Id(), sessioncontract.LoadOptions{}); true == loadResult.Found {
            t.Fatalf("expected the touch to bring nothing back for %s", heldSession.Id())
        }
    }

    if 0 != atomic.LoadInt64(&storage.touchCalls) {
        t.Fatalf("expected the buried ids never to reach the storage, got %d", storage.touchCalls)
    }
}

func TestNewManager_RefusesATouchIntervalWithSlidingOff(t *testing.T) {
    assertSessionFieldPanic(t, "the touch interval is set with sliding expiry off", "ManagerConfig.TouchInterval", func() {
        NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{TouchInterval: bound.Of(time.Minute)})
    })
}

func TestNewManager_RefusesSlidingOverAnUnlimitedTtl(t *testing.T) {
    assertSessionFieldPanic(t, "sliding expiry has nothing to slide under an unlimited ttl", "ManagerConfig.SlidingExpiry", func() {
        NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{Ttl: bound.UnlimitedDuration(), SlidingExpiry: true})
    })
}

func TestNewManager_RefusesATouchIntervalNotBelowTheTtl(t *testing.T) {
    for _, touchInterval := range []time.Duration{time.Hour, 2 * time.Hour} {
        assertSessionFieldPanic(t, "the touch interval is not below the ttl", "ManagerConfig.TouchInterval", func() {
            NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{Ttl: bound.Of(time.Hour), SlidingExpiry: true, TouchInterval: bound.Of(touchInterval)})
        })
    }

    NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{Ttl: bound.Of(time.Hour), SlidingExpiry: true, TouchInterval: bound.Of(time.Hour - time.Second)})
}

func TestNewManager_AnAbsentTouchIntervalIsHalfTheTtl(t *testing.T) {
    manager := NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{Ttl: bound.Of(time.Hour), SlidingExpiry: true})

    if 30*time.Minute != manager.touchInterval {
        t.Fatalf("expected half the ttl, got %s", manager.touchInterval)
    }
}

func TestNewManager_MaxSessionsPerAccountDefaultsToTenAndAdmitsUnlimited(t *testing.T) {
    manager := NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{})
    if limit, isSet := manager.maxPerAccount.Value(); false == isSet || DefaultMaxSessionsPerAccount != limit {
        t.Fatalf("expected the default cap, got %s", manager.maxPerAccount)
    }

    unlimited := NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{MaxSessionsPerAccount: bound.UnlimitedCount()})
    if false == unlimited.maxPerAccount.IsUnlimited() {
        t.Fatalf("expected no cap, got %s", unlimited.maxPerAccount)
    }

    assertSessionFieldPanic(t, "the limit is below its minimum", "ManagerConfig.MaxSessionsPerAccount", func() {
        NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{MaxSessionsPerAccount: bound.Of(0)})
    })
}

func signIn(t *testing.T, manager *Manager, account string) sessioncontract.Session {
    t.Helper()

    signedIn := mustSession(manager.NewSession(sessionRuntime()))
    signedIn.Set("userId", account)

    if admitErr := manager.AdmitSession(sessionRuntime(), signedIn, account); nil != admitErr {
        t.Fatalf("unexpected admit error: %v", admitErr)
    }

    return signedIn
}

func TestManager_AdmitSession_PastTheCapRemovesTheAccountsOldestAndBuriesIt(t *testing.T) {
    frozenClock := conformanceClock()
    manager := NewManager(NewInMemoryStorage(InMemoryStorageConfig{Clock: frozenClock}), ManagerConfig{Clock: frozenClock, MaxSessionsPerAccount: bound.Of(2)})

    oldest := signIn(t, manager, "u-1")
    heldCopy := mustSession(manager.Session(sessionRuntime(), oldest.Id()))
    signIn(t, manager, "u-1")
    newest := signIn(t, manager, "u-1")

    if nil != mustSession(manager.Session(sessionRuntime(), oldest.Id())) {
        t.Fatal("expected the oldest session ended")
    }

    if nil == mustSession(manager.Session(sessionRuntime(), newest.Id())) {
        t.Fatal("expected the newest session kept")
    }

    heldCopy.Set("cart", 1)

    if saveErr := manager.SaveSession(sessionRuntime(), heldCopy); false == errors.Is(saveErr, ErrSessionDeleted) {
        t.Fatalf("expected the evicted session refused as deleted, got %v", saveErr)
    }
}

func TestManager_AdmitSession_StoresTheSessionBeforeTheIndexNamesIt(t *testing.T) {
    manager := NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{})

    signedIn := signIn(t, manager, "u-1")

    loaded := mustSession(manager.Session(sessionRuntime(), signedIn.Id()))
    if nil == loaded || "u-1" != loaded.(*Session).accountOf() || true == loaded.Has(SessionKeyAccount) {
        t.Fatalf("expected the admitted session stored with its account, outside its values, got %v", loaded)
    }

    if admitErr := manager.AdmitSession(sessionRuntime(), loaded, ""); nil == admitErr {
        t.Fatal("expected an empty account refused")
    }
}

func TestManager_AdmitSession_TwoConcurrentSignInsOfOneAccountNeverHoldOneMoreThanTheCap(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        storage := factory(t, clock.NewSystemClock())
        manager := NewManager(storage, ManagerConfig{MaxSessionsPerAccount: bound.Of(3), OwnsStorage: true})
        defer manager.CloseWithContext(context.Background())

        signedIn := make([]sessioncontract.Session, 12)

        var waitGroup sync.WaitGroup
        for index := range signedIn {
            waitGroup.Add(1)

            go func() {
                defer waitGroup.Done()

                minted := mustSession(manager.NewSession(sessionRuntime()))
                minted.Set("userId", "u-1")

                if admitErr := manager.AdmitSession(sessionRuntime(), minted, "u-1"); nil != admitErr {
                    t.Errorf("unexpected admit error: %v", admitErr)
                }

                signedIn[index] = minted
            }()
        }

        waitGroup.Wait()

        held := 0
        for _, sessionInstance := range signedIn {
            if loadResult, _ := storage.Load(sessionRuntime(), sessionInstance.Id(), sessioncontract.LoadOptions{}); true == loadResult.Found {
                held++
            }
        }

        if 3 != held {
            t.Fatalf("expected the cap of 3 held, got %d", held)
        }

        for range 3 {
            signIn(t, manager, "u-1")
        }

        for _, sessionInstance := range signedIn {
            if loadResult, _ := storage.Load(sessionRuntime(), sessionInstance.Id(), sessioncontract.LoadOptions{}); true == loadResult.Found {
                t.Fatalf("expected every session kept by the race admitted, so three later sign-ins end it, %s survived", sessionInstance.Id())
            }
        }
    })
}

func TestManager_RegenerateSession_CarriesTheAccountToTheNewIdAndCountsItOnce(t *testing.T) {
    frozenClock := conformanceClock()
    manager := NewManager(NewInMemoryStorage(InMemoryStorageConfig{Clock: frozenClock}), ManagerConfig{Clock: frozenClock, MaxSessionsPerAccount: bound.Of(2)})

    first := signIn(t, manager, "u-1")
    second := signIn(t, manager, "u-1")

    rotated, rotateErr := manager.RegenerateSession(sessionRuntime(), mustSession(manager.Session(sessionRuntime(), second.Id())))
    if nil != rotateErr {
        t.Fatalf("unexpected rotation error: %v", rotateErr)
    }

    if saveErr := manager.SaveSession(sessionRuntime(), rotated); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    if nil == mustSession(manager.Session(sessionRuntime(), first.Id())) {
        t.Fatal("expected the rotation not to take a place: the first session was ended")
    }

    third := signIn(t, manager, "u-1")

    if nil != mustSession(manager.Session(sessionRuntime(), first.Id())) {
        t.Fatal("expected the third sign-in to end the oldest")
    }

    if nil == mustSession(manager.Session(sessionRuntime(), rotated.Id())) || nil == mustSession(manager.Session(sessionRuntime(), third.Id())) {
        t.Fatal("expected the rotated session counted under its account and kept")
    }
}

type admitHookStorage struct {
    *InMemoryStorage
    beforeAdmit  func()
    afterAdmit   func(evictedIds []string)
    failAdmits   int
    admitOptions []sessioncontract.AdmitOptions
}

func (instance *admitHookStorage) Admit(runtimeInstance containercontract.Runtime, sessionId string, account string, options sessioncontract.AdmitOptions) (sessioncontract.AdmitResult, error) {
    instance.admitOptions = append(instance.admitOptions, options)

    if 0 < instance.failAdmits {
        instance.failAdmits = instance.failAdmits - 1

        return sessioncontract.AdmitResult{}, errors.New("admit failed")
    }

    if nil != instance.beforeAdmit {
        instance.beforeAdmit()
    }

    admission, admitErr := instance.InMemoryStorage.Admit(runtimeInstance, sessionId, account, options)

    if nil != instance.afterAdmit {
        instance.afterAdmit(admission.EvictedIds)
    }

    return admission, admitErr
}

func TestManager_AdmitSession_AnEvictedSessionSavedWhileTheAdmissionRanIsRemovedAndRefusedAfter(t *testing.T) {
    frozenClock := conformanceClock()
    storage := &admitHookStorage{InMemoryStorage: NewInMemoryStorage(InMemoryStorageConfig{Clock: frozenClock})}
    manager := NewManager(storage, ManagerConfig{Clock: frozenClock, MaxSessionsPerAccount: bound.Of(1)})

    oldest := signIn(t, manager, "u-1")
    inFlight := mustSession(manager.Session(sessionRuntime(), oldest.Id()))
    inFlight.Set("cart", 1)

    var inFlightSaveErr error
    storage.afterAdmit = func(evictedIds []string) {
        if 1 == len(evictedIds) {
            storage.afterAdmit = nil
            inFlightSaveErr = manager.SaveSession(sessionRuntime(), inFlight)
        }
    }

    newest := signIn(t, manager, "u-1")

    if loadResult, _ := storage.Load(sessionRuntime(), oldest.Id(), sessioncontract.LoadOptions{}); true == loadResult.Found {
        t.Fatalf("expected the evicted session removed once the admission answered, the in-flight save answered %v", inFlightSaveErr)
    }

    if nil == mustSession(manager.Session(sessionRuntime(), newest.Id())) {
        t.Fatal("expected the new sign-in kept")
    }

    inFlight.Set("cart", 2)

    if saveErr := manager.SaveSession(sessionRuntime(), inFlight); false == errors.Is(saveErr, ErrSessionDeleted) {
        t.Fatalf("expected a later save of the evicted session refused as deleted, got %v", saveErr)
    }
}

func TestManager_AdmitSession_HandsTheStorageTheCapAndTheTombstoneRetention(t *testing.T) {
    storage := &admitHookStorage{InMemoryStorage: NewInMemoryStorage(InMemoryStorageConfig{})}
    manager := NewManager(storage, ManagerConfig{MaxSessionsPerAccount: bound.Of(4), TombstoneRetention: bound.Of(7 * time.Minute)})

    signIn(t, manager, "u-1")

    if 1 != len(storage.admitOptions) {
        t.Fatalf("expected one admission, got %d", len(storage.admitOptions))
    }

    limit, limitIsSet := storage.admitOptions[0].Limit.Value()
    retention, retentionIsSet := storage.admitOptions[0].Retention.Value()
    if false == limitIsSet || 4 != limit || false == retentionIsSet || 7*time.Minute != retention {
        t.Fatalf("expected the cap and the tombstone retention handed over, got %+v", storage.admitOptions[0])
    }
}

func TestManager_SaveSession_RefusesTheReservedAccountValueAndEndsNoSession(t *testing.T) {
    manager := NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{MaxSessionsPerAccount: bound.Of(1)})

    victim := signIn(t, manager, "victim")

    forged := mustSession(manager.NewSession(sessionRuntime()))
    forged.Set(SessionKeyAccount, "victim")

    if saveErr := manager.SaveSession(sessionRuntime(), forged); nil == saveErr || "the session value is reserved for the session manager" != saveErr.Error() {
        t.Fatalf("expected the reserved value refused, got %v", saveErr)
    }

    if nil == mustSession(manager.Session(sessionRuntime(), victim.Id())) {
        t.Fatal("expected the victim's session kept")
    }
}

func TestManager_RegenerateSession_CarriesTheAccountTheValuesCannotReach(t *testing.T) {
    manager := NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{MaxSessionsPerAccount: bound.Of(1)})

    signedIn := signIn(t, manager, "u-1")

    loaded := mustSession(manager.Session(sessionRuntime(), signedIn.Id()))
    if _, inValues := loaded.All()[SessionKeyAccount]; true == inValues {
        t.Fatalf("expected the account outside the values, got %v", loaded.All())
    }

    loaded.Delete(SessionKeyAccount)

    rotated, rotateErr := manager.RegenerateSession(sessionRuntime(), loaded)
    if nil != rotateErr {
        t.Fatalf("unexpected rotation error: %v", rotateErr)
    }

    if saveErr := manager.SaveSession(sessionRuntime(), rotated); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    signIn(t, manager, "u-1")

    if nil != mustSession(manager.Session(sessionRuntime(), rotated.Id())) {
        t.Fatal("expected the rotated session counted under its account and ended by the next sign-in past the cap of 1")
    }
}

func TestManager_SaveSession_ARotatedSessionWhoseAdmissionFailedIsAdmittedAtTheNextSave(t *testing.T) {
    storage := &admitHookStorage{InMemoryStorage: NewInMemoryStorage(InMemoryStorageConfig{})}
    manager := NewManager(storage, ManagerConfig{MaxSessionsPerAccount: bound.Of(1)})

    signedIn := signIn(t, manager, "u-1")

    rotated, rotateErr := manager.RegenerateSession(sessionRuntime(), mustSession(manager.Session(sessionRuntime(), signedIn.Id())))
    if nil != rotateErr {
        t.Fatalf("unexpected rotation error: %v", rotateErr)
    }

    storage.failAdmits = 1

    if saveErr := manager.SaveSession(sessionRuntime(), rotated); nil == saveErr {
        t.Fatal("expected the failed admission answered")
    }

    if saveErr := manager.SaveSession(sessionRuntime(), rotated); nil != saveErr {
        t.Fatalf("unexpected save error on the retry: %v", saveErr)
    }

    if "u-1" != storage.sessions[rotated.Id()].admission.account {
        t.Fatalf("expected the retry to admit the rotated session, got %+v", storage.sessions[rotated.Id()].admission)
    }
}

func TestManager_AdmitSession_AnEvictedIdUnderTheAdmittedIdsStripeIsFencedWithoutWaiting(t *testing.T) {
    storage := NewInMemoryStorage(InMemoryStorageConfig{})
    manager := NewManager(storage, ManagerConfig{MaxSessionsPerAccount: bound.Of(1), StorageTimeout: bound.Of(2 * time.Second)})

    oldestId := fmt.Sprintf("%032x", 1)
    newestId := ""
    for candidate := 2; "" == newestId; candidate++ {
        if candidateId := fmt.Sprintf("%032x", candidate); manager.sessionStripeOf(oldestId) == manager.sessionStripeOf(candidateId) {
            newestId = candidateId
        }
    }

    for _, sessionId := range []string{oldestId, newestId} {
        mustStore(t, storage, sessionId, time.Hour)
    }

    if admitErr := manager.AdmitSession(sessionRuntime(), mustSession(manager.Session(sessionRuntime(), oldestId)), "u-1"); nil != admitErr {
        t.Fatalf("unexpected admit error: %v", admitErr)
    }

    startedAt := time.Now()

    if admitErr := manager.AdmitSession(sessionRuntime(), mustSession(manager.Session(sessionRuntime(), newestId)), "u-1"); nil != admitErr || time.Second < time.Since(startedAt) {
        t.Fatalf("expected the eviction fenced without waiting on the stripe the admission holds, got %v after %s", admitErr, time.Since(startedAt))
    }

    requireHeld(t, storage, map[string]bool{oldestId: false, newestId: true})
}

func TestManager_SaveSession_RefusesTheReservedAdmissionMarker(t *testing.T) {
    manager := NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{})

    forged := mustSession(manager.NewSession(sessionRuntime()))
    forged.Set(SessionKeyAdmissionPending, true)

    if saveErr := manager.SaveSession(sessionRuntime(), forged); nil == saveErr || "the session value is reserved for the session manager" != saveErr.Error() {
        t.Fatalf("expected the reserved marker refused, got %v", saveErr)
    }
}

func TestManager_AdmitSession_MarksTheSaveBeforeTheAdmissionAndTheLoadTakesTheMarkOut(t *testing.T) {
    storage := &admitHookStorage{InMemoryStorage: NewInMemoryStorage(InMemoryStorageConfig{})}
    manager := NewManager(storage, ManagerConfig{})

    pendingAtAdmission := any(nil)
    pendingAfterAdmission := any(nil)

    signedIn := mustSession(manager.NewSession(sessionRuntime()))
    signedIn.Set("userId", "u-1")

    storage.beforeAdmit = func() {
        storage.beforeAdmit = nil
        loadResult, _ := storage.InMemoryStorage.Load(sessionRuntime(), signedIn.Id(), sessioncontract.LoadOptions{})
        stored := loadResult.Values
        pendingAtAdmission = stored[SessionKeyAdmissionPending]
    }

    storage.afterAdmit = func(evictedIds []string) {
        storage.afterAdmit = nil
        loadResult, _ := storage.InMemoryStorage.Load(sessionRuntime(), signedIn.Id(), sessioncontract.LoadOptions{})
        stored := loadResult.Values
        pendingAfterAdmission = stored[SessionKeyAdmissionPending]
    }

    if admitErr := manager.AdmitSession(sessionRuntime(), signedIn, "u-1"); nil != admitErr {
        t.Fatalf("unexpected admit error: %v", admitErr)
    }

    if true != pendingAtAdmission || nil != pendingAfterAdmission {
        t.Fatalf("expected the save before the admission marked pending and the admission to take the mark out, got %v then %v", pendingAtAdmission, pendingAfterAdmission)
    }

    loaded := mustSession(manager.Session(sessionRuntime(), signedIn.Id()))
    if _, carried := loaded.All()[SessionKeyAdmissionPending]; true == carried {
        t.Fatalf("expected the marker out of the values, got %v", loaded.All())
    }

    loaded.Set("cart", 1)
    if saveErr := manager.SaveSession(sessionRuntime(), loaded); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    loadResult, _ := storage.InMemoryStorage.Load(sessionRuntime(), signedIn.Id(), sessioncontract.LoadOptions{})
    stored := loadResult.Values
    if _, carried := stored[SessionKeyAdmissionPending]; true == carried {
        t.Fatalf("expected a save after the admission unmarked, got %v", stored)
    }
}

func TestManager_Session_AnEntrySavedAndNeverAdmittedIsAdmittedAtTheNextSave(t *testing.T) {
    storage := &admitHookStorage{InMemoryStorage: NewInMemoryStorage(InMemoryStorageConfig{})}
    manager := NewManager(storage, ManagerConfig{MaxSessionsPerAccount: bound.Of(1)})

    admitted := mustSession(manager.NewSession(sessionRuntime()))
    admitted.Set("userId", "u-1")
    if admitErr := manager.AdmitSession(sessionRuntime(), admitted, "u-1"); nil != admitErr {
        t.Fatalf("unexpected admit error: %v", admitErr)
    }

    crashed := mustSession(manager.NewSession(sessionRuntime()))
    if saveErr := storage.Save(sessionRuntime(), crashed.Id(), map[string]any{"userId": "u-1", SessionKeyAccount: "u-1", SessionKeyAdmissionPending: true}, bound.Of(time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    loaded := mustSession(manager.Session(sessionRuntime(), crashed.Id()))
    if _, carried := loaded.All()[SessionKeyAdmissionPending]; true == carried {
        t.Fatalf("expected the marker out of the values, got %v", loaded.All())
    }

    loaded.Set("cart", 1)
    if saveErr := manager.SaveSession(sessionRuntime(), loaded); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    if loadResult, _ := storage.Load(sessionRuntime(), admitted.Id(), sessioncontract.LoadOptions{}); true == loadResult.Found {
        t.Fatal("expected the admission the next save ran to end the account's older session under a cap of 1")
    }

    loadResult, _ := storage.Load(sessionRuntime(), crashed.Id(), sessioncontract.LoadOptions{})
    held := loadResult.Found
    stored := loadResult.Values
    if false == held {
        t.Fatal("expected the admitted session held")
    }

    if _, carried := stored[SessionKeyAdmissionPending]; true == carried {
        t.Fatalf("expected the save after the admission unmarked, got %v", stored)
    }

    loaded.Set("cart", 2)
    if saveErr := manager.SaveSession(sessionRuntime(), loaded); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    if 2 != len(storage.admitOptions) {
        t.Fatalf("expected the sign-in and the recovered admission only, got %d admissions", len(storage.admitOptions))
    }
}

type fencingSaveStorage struct {
    *InMemoryStorage
    refusal error
}

func (instance *fencingSaveStorage) Save(runtimeInstance containercontract.Runtime, sessionId string, data map[string]any, ttl bound.Duration, options sessioncontract.SaveOptions) error {
    return instance.refusal
}

func TestManager_SaveSession_AStorageFenceRefusalIsNoInfrastructureFailure(t *testing.T) {
    refusals := map[string]error{
        "deleted": exception.NewError("session was deleted and cannot be saved again", nil, ErrSessionDeleted),
        "rotated": exception.NewError("session was rotated away and cannot be saved again", nil, errors.Join(ErrSessionDeleted, ErrSessionRotated)),
    }

    for name, refusal := range refusals {
        t.Run(name, func(t *testing.T) {
            storage := &fencingSaveStorage{InMemoryStorage: NewInMemoryStorage(InMemoryStorageConfig{}), refusal: refusal}
            defer storage.CloseWithContext(context.Background())

            manager := NewManager(storage, ManagerConfig{})

            minted := mustSession(manager.NewSession(sessionRuntime()))
            minted.Set("cart", 1)

            saveErr := manager.SaveSession(sessionRuntime(), minted)
            if false == exception.ChainIs(saveErr, ErrSessionDeleted) || true == exception.IsInfrastructureFailure(saveErr) || true == exception.AnswersUnavailable(saveErr) {
                t.Fatalf("expected the fence answered as a deletion and no outage, got %v", saveErr)
            }

            if "rotated" == name && false == exception.ChainIs(saveErr, ErrSessionRotated) {
                t.Fatalf("expected the rotation kept in the chain, got %v", saveErr)
            }
        })
    }
}

type fencingDeleteStorage struct {
    *InMemoryStorage
    refusal error
}

func (instance *fencingDeleteStorage) Delete(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.DeleteOptions) error {
    _ = instance.InMemoryStorage.Delete(runtimeInstance, sessionId, options)

    return instance.refusal
}

func TestManager_RegenerateSession_AStorageFenceRefusalIsBuriedUnderTheFencesCause(t *testing.T) {
    refusals := map[string]error{
        "deleted": exception.NewError("session was deleted and cannot be rotated", nil, ErrSessionDeleted),
        "rotated": exception.NewError("session was rotated away and cannot be rotated", nil, errors.Join(ErrSessionDeleted, ErrSessionRotated)),
    }

    for name, refusal := range refusals {
        t.Run(name, func(t *testing.T) {
            storage := &fencingDeleteStorage{InMemoryStorage: NewInMemoryStorage(InMemoryStorageConfig{}), refusal: refusal}
            defer storage.CloseWithContext(context.Background())

            manager := NewManager(storage, ManagerConfig{})
            loaded := mustSession(manager.Session(sessionRuntime(), seededSessionOf(t, manager).Id()))

            rotated, rotateErr := manager.RegenerateSession(sessionRuntime(), loaded)
            if nil != rotated || false == exception.ChainIs(rotateErr, ErrSessionDeleted) || true == exception.AnswersUnavailable(rotateErr) {
                t.Fatalf("expected the rotation refused as a deletion and no outage, got %v %v", rotated, rotateErr)
            }

            loaded.Set("cart", 1)

            saveErr := manager.SaveSession(sessionRuntime(), loaded)
            if false == exception.ChainIs(saveErr, ErrSessionDeleted) || ("rotated" == name) != exception.ChainIs(saveErr, ErrSessionRotated) {
                t.Fatalf("expected the write-back refused with the fence's cause, got %v", saveErr)
            }
        })
    }
}

type idlessAdmissionStorage struct {
    *InMemoryStorage
}

func (instance *idlessAdmissionStorage) Admit(runtimeInstance containercontract.Runtime, sessionId string, account string, options sessioncontract.AdmitOptions) (sessioncontract.AdmitResult, error) {
    admission, admitErr := instance.InMemoryStorage.Admit(runtimeInstance, sessionId, account, options)

    return sessioncontract.AdmitResult{EvictedCount: admission.EvictedCount}, admitErr
}

func TestManager_AdmitSession_JournalsTheCountAStorageNamingNoIdRemoved(t *testing.T) {
    logger := &recordingJournalLogger{}
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    registerErr := serviceContainer.Register(
        logging.ServiceLogger,
        func(resolver containercontract.Resolver) (loggingcontract.Logger, error) {
            return logger, nil
        },
        container.RegisterOptions{},
    )
    if nil != registerErr {
        t.Fatalf("unexpected logger register error: %v", registerErr)
    }

    loggedRuntime := runtime.NewRun(context.Background(), serviceContainer.NewScope())

    storage := &idlessAdmissionStorage{InMemoryStorage: NewInMemoryStorage(InMemoryStorageConfig{})}
    defer storage.CloseWithContext(context.Background())

    manager := NewManager(storage, ManagerConfig{MaxSessionsPerAccount: bound.Of(1)})

    for range 3 {
        minted := mustSession(manager.NewSession(loggedRuntime))
        minted.Set("userId", "u-1")

        if admitErr := manager.AdmitSession(loggedRuntime, minted, "u-1"); nil != admitErr {
            t.Fatalf("unexpected admit error: %v", admitErr)
        }
    }

    ended := []any{}
    for _, record := range logger.records {
        if "the sign-in ended the account's oldest sessions past its cap" == record.message {
            ended = append(ended, record.context["ended"])
        }
    }

    if 2 != len(ended) || 1 != ended[0] || 1 != ended[1] {
        t.Fatalf("expected each of the two later sign-ins journalled ending one session, got %v", ended)
    }
}

type sessionTtlRecordingStorage struct {
    *InMemoryStorage
    mutex     sync.Mutex
    saveTtls  []bound.Duration
    touchTtls []bound.Duration
}

func (instance *sessionTtlRecordingStorage) Save(runtimeInstance containercontract.Runtime, sessionId string, data map[string]any, ttl bound.Duration, options sessioncontract.SaveOptions) error {
    instance.mutex.Lock()
    instance.saveTtls = append(instance.saveTtls, ttl)
    instance.mutex.Unlock()

    return instance.InMemoryStorage.Save(runtimeInstance, sessionId, data, ttl, options)
}

func (instance *sessionTtlRecordingStorage) Touch(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.TouchOptions) (bool, error) {
    instance.mutex.Lock()
    instance.touchTtls = append(instance.touchTtls, ttl)
    instance.mutex.Unlock()

    return instance.InMemoryStorage.Touch(runtimeInstance, sessionId, ttl, options)
}

func (instance *sessionTtlRecordingStorage) lastSaveTtl() bound.Duration {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return instance.saveTtls[len(instance.saveTtls)-1]
}

func newSessionTtlManager(frozenClock *clock.FrozenClock, maxSessionTtl bound.Duration) (*Manager, *sessionTtlRecordingStorage) {
    storage := &sessionTtlRecordingStorage{InMemoryStorage: NewInMemoryStorage(InMemoryStorageConfig{Clock: frozenClock})}

    return NewManager(storage, ManagerConfig{
        Ttl:           bound.Of(time.Hour),
        Clock:         frozenClock,
        SlidingExpiry: true,
        MaxSessionTtl: maxSessionTtl,
    }), storage
}

func TestManager_SetSessionTtl_ASessionsOwnTtlIsSavedAndTouchedWithIt(t *testing.T) {
    frozenClock := conformanceClock()
    manager, storage := newSessionTtlManager(frozenClock, bound.Of(30*24*time.Hour))

    minted := mustSession(manager.NewSession(sessionRuntime()))
    minted.Set("userId", "u-1")

    if setErr := manager.SetSessionTtl(minted, bound.Of(7*24*time.Hour)); nil != setErr {
        t.Fatalf("unexpected set error: %v", setErr)
    }

    if saveErr := manager.SaveSession(sessionRuntime(), minted); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    if value, _ := storage.lastSaveTtl().Value(); 7*24*time.Hour != value {
        t.Fatalf("expected the save under the session's own 168h, got %s", storage.lastSaveTtl())
    }

    frozenClock.Advance(2 * time.Hour)

    loaded := mustSession(manager.Session(sessionRuntime(), minted.Id()))
    if nil == loaded {
        t.Fatal("expected the session alive past the manager's 1h ttl")
    }

    if _, touchErr := manager.TouchSession(sessionRuntime(), loaded); nil != touchErr {
        t.Fatalf("unexpected touch error: %v", touchErr)
    }

    if 1 != len(storage.touchTtls) {
        t.Fatalf("expected one touch, got %d", len(storage.touchTtls))
    }

    if value, _ := storage.touchTtls[0].Value(); 7*24*time.Hour != value {
        t.Fatalf("expected the touch under the session's own 168h, got %s", storage.touchTtls[0])
    }
}

func TestManager_SetSessionTtl_IsPersistedBesideTheValuesAndNeverAmongThem(t *testing.T) {
    frozenClock := conformanceClock()
    manager, storage := newSessionTtlManager(frozenClock, bound.Of(30*24*time.Hour))

    minted := mustSession(manager.NewSession(sessionRuntime()))
    minted.Set("userId", "u-1")
    _ = manager.SetSessionTtl(minted, bound.Of(48*time.Hour))
    _ = manager.SaveSession(sessionRuntime(), minted)

    loadResult, _ := storage.InMemoryStorage.Load(sessionRuntime(), minted.Id(), sessioncontract.LoadOptions{})
    stored := loadResult.Values
    if "48h0m0s" != stored[SessionKeyTtl] {
        t.Fatalf("expected the ttl stored under %s, got %v", SessionKeyTtl, stored[SessionKeyTtl])
    }

    loaded := mustSession(manager.Session(sessionRuntime(), minted.Id()))
    if _, carried := loaded.All()[SessionKeyTtl]; true == carried || true == loaded.Has(SessionKeyTtl) {
        t.Fatal("expected the ttl never among the values")
    }

    if value, _ := loaded.(*Session).Ttl().Value(); 48*time.Hour != value {
        t.Fatalf("expected the loaded session to carry its 48h, got %s", loaded.(*Session).Ttl())
    }

    loaded.Set("seen", true)
    _ = manager.SaveSession(sessionRuntime(), loaded)

    if value, _ := storage.lastSaveTtl().Value(); 48*time.Hour != value {
        t.Fatalf("expected a later save to keep the 48h, got %s", storage.lastSaveTtl())
    }
}

func TestManager_SetSessionTtl_AbsentMaxSessionTtlRefusesALongerTtlNamingTheField(t *testing.T) {
    manager, _ := newSessionTtlManager(conformanceClock(), bound.Duration{})

    minted := mustSession(manager.NewSession(sessionRuntime()))

    setErr := manager.SetSessionTtl(minted, bound.Of(2*time.Hour))

    var refusal *exception.Error
    if false == errors.As(setErr, &refusal) || "ManagerConfig.MaxSessionTtl" != refusal.Context()["maximumField"] {
        t.Fatalf("expected a refusal naming ManagerConfig.MaxSessionTtl, got %v", setErr)
    }

    if true == minted.IsModified() {
        t.Fatal("expected a refused ttl to leave the session untouched")
    }

    if shorterErr := manager.SetSessionTtl(minted, bound.Of(30*time.Minute)); nil != shorterErr {
        t.Fatalf("expected a ttl within the manager's accepted, got %v", shorterErr)
    }
}

func TestManager_SetSessionTtl_AnAbsentTtlGoesBackToTheManagers(t *testing.T) {
    manager, storage := newSessionTtlManager(conformanceClock(), bound.Of(30*24*time.Hour))

    minted := mustSession(manager.NewSession(sessionRuntime()))
    _ = manager.SetSessionTtl(minted, bound.Of(48*time.Hour))
    _ = manager.SetSessionTtl(minted, bound.Duration{})
    _ = manager.SaveSession(sessionRuntime(), minted)

    if value, _ := storage.lastSaveTtl().Value(); time.Hour != value {
        t.Fatalf("expected the manager's 1h, got %s", storage.lastSaveTtl())
    }

    loadResult, _ := storage.InMemoryStorage.Load(sessionRuntime(), minted.Id(), sessioncontract.LoadOptions{})
    stored := loadResult.Values
    if _, carried := stored[SessionKeyTtl]; true == carried {
        t.Fatal("expected no ttl stored for a session on the manager's")
    }
}

func TestManager_SetSessionTtl_IsCarriedAcrossARotation(t *testing.T) {
    manager, storage := newSessionTtlManager(conformanceClock(), bound.Of(30*24*time.Hour))

    minted := mustSession(manager.NewSession(sessionRuntime()))
    _ = manager.SetSessionTtl(minted, bound.Of(48*time.Hour))
    _ = manager.SaveSession(sessionRuntime(), minted)

    rotated, rotateErr := manager.RegenerateSession(sessionRuntime(), mustSession(manager.Session(sessionRuntime(), minted.Id())))
    if nil != rotateErr {
        t.Fatalf("unexpected rotation error: %v", rotateErr)
    }

    _ = manager.SaveSession(sessionRuntime(), rotated)

    if value, _ := storage.lastSaveTtl().Value(); 48*time.Hour != value {
        t.Fatalf("expected the rotated session saved under its 48h, got %s", storage.lastSaveTtl())
    }
}

func TestManager_SaveSession_RefusesAValueUnderTheTtlKey(t *testing.T) {
    manager, _ := newSessionTtlManager(conformanceClock(), bound.Duration{})

    minted := mustSession(manager.NewSession(sessionRuntime()))
    minted.Set(SessionKeyTtl, "720h")

    saveErr := manager.SaveSession(sessionRuntime(), minted)
    if nil == saveErr || false == strings.Contains(saveErr.Error(), "reserved for the session manager") {
        t.Fatalf("expected the reserved key refused, got %v", saveErr)
    }
}

func TestManager_Session_AStoredTtlAboveALoweredMaximumIsReadAsTheMaximum(t *testing.T) {
    frozenClock := conformanceClock()
    storage := NewInMemoryStorage(InMemoryStorageConfig{Clock: frozenClock})

    _ = storage.Save(sessionRuntime(), "0123456789abcdef0123456789abcdef", map[string]any{SessionKeyTtl: "720h0m0s"}, bound.Of(720*time.Hour), sessioncontract.SaveOptions{})
    _ = storage.Save(sessionRuntime(), "fedcba9876543210fedcba9876543210", map[string]any{SessionKeyTtl: "not a duration"}, bound.Of(time.Hour), sessioncontract.SaveOptions{})

    manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(time.Hour), Clock: frozenClock, MaxSessionTtl: bound.Of(48 * time.Hour)})

    clamped := mustSession(manager.Session(sessionRuntime(), "0123456789abcdef0123456789abcdef"))
    if value, _ := clamped.(*Session).Ttl().Value(); 48*time.Hour != value {
        t.Fatalf("expected the stored 720h read as the 48h maximum, got %s", clamped.(*Session).Ttl())
    }

    unreadable := mustSession(manager.Session(sessionRuntime(), "fedcba9876543210fedcba9876543210"))
    if false == unreadable.(*Session).Ttl().IsAbsent() || true == unreadable.Has(SessionKeyTtl) {
        t.Fatalf("expected an unreadable stored ttl read as the manager's, got %s", unreadable.(*Session).Ttl())
    }
}

func TestNewManager_RefusesAMaxSessionTtlBelowTheTtlNamingTheField(t *testing.T) {
    assertSessionFieldPanic(t, "the maximum session ttl is below the ttl", "ManagerConfig.MaxSessionTtl", func() {
        NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{Ttl: bound.Of(time.Hour), MaxSessionTtl: bound.Of(time.Minute)})
    })

    assertSessionFieldPanic(t, "the maximum session ttl is below the ttl", "ManagerConfig.MaxSessionTtl", func() {
        NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{Ttl: bound.UnlimitedDuration(), MaxSessionTtl: bound.Of(time.Hour)})
    })
}

func TestManager_SetSessionTtl_RefusesAForeignAnUnavailableAndANilSession(t *testing.T) {
    manager, _ := newSessionTtlManager(conformanceClock(), bound.Of(48*time.Hour))

    if setErr := manager.SetSessionTtl(nil, bound.Of(time.Hour)); nil == setErr {
        t.Fatal("expected a nil session refused")
    }

    if setErr := manager.SetSessionTtl(&foreignSession{id: "0123456789abcdef0123456789abcdef", values: map[string]any{}}, bound.Of(time.Hour)); nil == setErr {
        t.Fatal("expected a session the manager did not answer refused")
    }

    if setErr := manager.SetSessionTtl(NewUnavailableSession(errors.New("down")), bound.Of(time.Hour)); nil == setErr {
        t.Fatal("expected an unavailable session refused")
    }
}

func TestManager_SetSessionTtl_ATtlAtTheMaximumIsAcceptedAndAnUnlimitedOneUnderABoundedMaximumRefused(t *testing.T) {
    manager, _ := newSessionTtlManager(conformanceClock(), bound.Of(48*time.Hour))

    minted := mustSession(manager.NewSession(sessionRuntime()))

    if atMaximumErr := manager.SetSessionTtl(minted, bound.Of(48*time.Hour)); nil != atMaximumErr {
        t.Fatalf("expected a ttl at the maximum accepted, got %v", atMaximumErr)
    }

    if unlimitedErr := manager.SetSessionTtl(minted, bound.UnlimitedDuration()); nil == unlimitedErr {
        t.Fatal("expected an unlimited ttl refused under a bounded maximum")
    }

    if concrete, isConcrete := minted.(*Session); false == isConcrete || bound.Of(48*time.Hour) != concrete.Ttl() {
        t.Fatalf("expected the refused ttl to leave the 48h one, got %v", minted)
    }
}

func TestManager_Session_AStoredTtlAboveALoweredMaximumIsShortenedAtLoadWithoutMarkingTheSession(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        for _, storedTtl := range []bound.Duration{bound.Of(720 * time.Hour), bound.UnlimitedDuration()} {
            frozenClock := conformanceClock()
            storage := factory(t, frozenClock)
            sessionId := "0123456789abcdef0123456789abcdef"

            if saveErr := storage.Save(sessionRuntime(), sessionId, map[string]any{SessionKeyTtl: storedTtl.String(), "userId": "u-1"}, storedTtl, sessioncontract.SaveOptions{}); nil != saveErr {
                t.Fatalf("unexpected save error: %v", saveErr)
            }

            manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(time.Hour), Clock: frozenClock, SlidingExpiry: true, MaxSessionTtl: bound.Of(48 * time.Hour)})

            loaded := mustSession(manager.Session(sessionRuntime(), sessionId))
            if _, modified, _ := Snapshot(loaded); true == modified {
                t.Fatalf("expected a %s session clamped to the maximum left unmarked", storedTtl)
            }

            if ttl, _ := loaded.(*Session).Ttl().Value(); 48*time.Hour != ttl {
                t.Fatalf("expected the clamped ttl reported, got %s", ttl)
            }

            /* the shorten stores the maximum as the entry's ttl, so the next read shortens nothing */
            loadResult, _ := storage.Load(sessionRuntime(), sessionId, sessioncontract.LoadOptions{})
            data := loadResult.Values
            if "48h0m0s" != data[SessionKeyTtl] || "u-1" != data["userId"] {
                t.Fatalf("expected the maximum stored as the ttl beside the values, got %v", data)
            }

            frozenClock.Advance(47 * time.Hour)
            if laterRead := mustSession(manager.Session(sessionRuntime(), sessionId)); false == laterRead.(*Session).clampedUntil.IsZero() {
                t.Fatalf("expected the %s entry's later read not clamped", storedTtl)
            }

            frozenClock.Advance(time.Hour + time.Second)

            if gone, _ := manager.Session(sessionRuntime(), sessionId); nil != gone {
                t.Fatalf("expected the %s entry gone 48h after its first read under the maximum", storedTtl)
            }
        }
    })
}

func TestManager_Session_ALoweredMaximumNeverLengthensAnEntryNearItsEnd(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        frozenClock := conformanceClock()
        storage := factory(t, frozenClock)
        sessionId := "0123456789abcdef0123456789abcdef"

        if saveErr := storage.Save(sessionRuntime(), sessionId, map[string]any{SessionKeyTtl: "720h0m0s", "userId": "u-1"}, bound.Of(720*time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
            t.Fatalf("unexpected save error: %v", saveErr)
        }

        frozenClock.Advance(719 * time.Hour)

        manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(time.Hour), Clock: frozenClock, MaxSessionTtl: bound.Of(48 * time.Hour)})
        loaded := mustSession(manager.Session(sessionRuntime(), sessionId))
        if saveErr := manager.SaveSession(sessionRuntime(), loaded); nil != saveErr {
            t.Fatalf("unexpected save error: %v", saveErr)
        }

        frozenClock.Advance(time.Hour + time.Second)

        if gone, _ := manager.Session(sessionRuntime(), sessionId); nil != gone {
            t.Fatal("expected the entry gone at the end it had, not lengthened by a read under the lowered maximum")
        }
    })
}

func TestManager_Session_ARequestThatLoadedAClampedSessionAndEndsLastBringsNothingBack(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        for _, sliding := range []bool{true, false} {
            for _, ending := range []string{"changed", "signed out", "rotated"} {
                frozenClock := conformanceClock()
                storage := factory(t, frozenClock)
                sessionId := "0123456789abcdef0123456789abcdef"

                if saveErr := storage.Save(sessionRuntime(), sessionId, map[string]any{SessionKeyTtl: "720h0m0s", "userId": "u-1", "cart": "1"}, bound.Of(720*time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
                    t.Fatalf("unexpected save error: %v", saveErr)
                }

                manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(time.Hour), Clock: frozenClock, SlidingExpiry: sliding, MaxSessionTtl: bound.Of(48 * time.Hour)})

                stream := mustSession(manager.Session(sessionRuntime(), sessionId))

                ordinary := mustSession(manager.Session(sessionRuntime(), sessionId))
                ordinary.Set("cart", "2")
                if saveErr := manager.SaveSession(sessionRuntime(), ordinary); nil != saveErr {
                    t.Fatalf("unexpected save error: %v", saveErr)
                }

                switch ending {
                case "signed out":
                    if deleteErr := manager.DeleteSession(sessionRuntime(), sessionId); nil != deleteErr {
                        t.Fatalf("unexpected delete error: %v", deleteErr)
                    }
                case "rotated":
                    rotating := mustSession(manager.Session(sessionRuntime(), sessionId))
                    if _, regenerateErr := manager.RegenerateSession(sessionRuntime(), rotating); nil != regenerateErr {
                        t.Fatalf("unexpected regenerate error: %v", regenerateErr)
                    }
                }

                frozenClock.Advance(6 * time.Minute)

                if saveErr := manager.SaveSession(sessionRuntime(), stream); nil != saveErr {
                    t.Fatalf("%s, sliding %v: unexpected save error at the stream's end: %v", ending, sliding, saveErr)
                }

                if _, touchErr := manager.TouchSession(sessionRuntime(), stream); nil != touchErr {
                    t.Fatalf("%s, sliding %v: unexpected touch error at the stream's end: %v", ending, sliding, touchErr)
                }

                loadResult, _ := storage.Load(sessionRuntime(), sessionId, sessioncontract.LoadOptions{})
                exists := loadResult.Found
                data := loadResult.Values
                if "changed" == ending && (false == exists || "2" != data["cart"]) {
                    t.Fatalf("sliding %v: expected the change kept, got %v", sliding, data)
                }

                if "changed" != ending && true == exists {
                    t.Fatalf("%s, sliding %v: expected the old id gone, got %v", ending, sliding, data)
                }
            }
        }
    })
}

func TestManager_TouchSession_AnOwnTtlAtOrBelowTheTouchIntervalStillSlides(t *testing.T) {
    for _, ownTtl := range []time.Duration{20 * time.Minute, 30 * time.Minute} {
        frozenClock := conformanceClock()
        manager, _ := newSessionTtlManager(frozenClock, bound.Of(48*time.Hour))

        minted := mustSession(manager.NewSession(sessionRuntime()))
        minted.Set("userId", "u-1")
        if setErr := manager.SetSessionTtl(minted, bound.Of(ownTtl)); nil != setErr {
            t.Fatalf("unexpected set error: %v", setErr)
        }

        if saveErr := manager.SaveSession(sessionRuntime(), minted); nil != saveErr {
            t.Fatalf("unexpected save error: %v", saveErr)
        }

        wrote := 0
        for elapsed := 5 * time.Minute; elapsed <= 3*time.Hour; elapsed += 5 * time.Minute {
            frozenClock.Advance(5 * time.Minute)

            loaded := mustSession(manager.Session(sessionRuntime(), minted.Id()))
            if nil == loaded {
                t.Fatalf("expected an own ttl of %s alive at %s under a request every 5 minutes", ownTtl, elapsed)
            }

            touched, touchErr := manager.TouchSession(sessionRuntime(), loaded)
            if nil != touchErr {
                t.Fatalf("unexpected touch error: %v", touchErr)
            }

            if true == touched {
                wrote++
            }
        }

        if 0 == wrote || 36 == wrote {
            t.Fatalf("expected an own ttl of %s touched now and then, not on every request, got %d of 36", ownTtl, wrote)
        }
    }
}

func TestManager_TouchSession_AnswersWhetherItMovedTheStoredExpiry(t *testing.T) {
    frozenClock := conformanceClock()
    manager, _ := newSessionTtlManager(frozenClock, bound.Of(48*time.Hour))

    minted := mustSession(manager.NewSession(sessionRuntime()))
    minted.Set("userId", "u-1")
    if saveErr := manager.SaveSession(sessionRuntime(), minted); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    frozenClock.Advance(time.Minute)
    if touched, touchErr := manager.TouchSession(sessionRuntime(), mustSession(manager.Session(sessionRuntime(), minted.Id()))); nil != touchErr || true == touched {
        t.Fatalf("expected a fresh entry not touched, got %v, %v", touched, touchErr)
    }

    frozenClock.Advance(40 * time.Minute)
    if touched, touchErr := manager.TouchSession(sessionRuntime(), mustSession(manager.Session(sessionRuntime(), minted.Id()))); nil != touchErr || false == touched {
        t.Fatalf("expected an entry past its touch interval touched, got %v, %v", touched, touchErr)
    }
}

type doorFailingStorage struct {
    sessioncontract.Storage
    failingDoor string
    failure     error
    cancel      context.CancelFunc
}

func (instance *doorFailingStorage) fail(door string) error {
    if door != instance.failingDoor {
        return nil
    }

    if nil != instance.cancel {
        instance.cancel()
    }

    return instance.failure
}

func (instance *doorFailingStorage) Load(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.LoadOptions) (sessioncontract.LoadResult, error) {
    if failErr := instance.fail("Load"); nil != failErr {
        return sessioncontract.LoadResult{}, failErr
    }

    return instance.Storage.Load(runtimeInstance, sessionId, options)
}

func (instance *doorFailingStorage) Save(runtimeInstance containercontract.Runtime, sessionId string, data map[string]any, ttl bound.Duration, options sessioncontract.SaveOptions) error {
    if failErr := instance.fail("Save"); nil != failErr {
        return failErr
    }

    return instance.Storage.Save(runtimeInstance, sessionId, data, ttl, options)
}

func (instance *doorFailingStorage) Delete(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.DeleteOptions) error {
    if failErr := instance.fail("Delete"); nil != failErr {
        return failErr
    }

    return instance.Storage.Delete(runtimeInstance, sessionId, options)
}

func (instance *doorFailingStorage) Touch(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.TouchOptions) (bool, error) {
    if failErr := instance.fail("Touch"); nil != failErr {
        return false, failErr
    }

    return instance.Storage.Touch(runtimeInstance, sessionId, ttl, options)
}

func (instance *doorFailingStorage) Shorten(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.ShortenOptions) (bool, error) {
    if failErr := instance.fail("Shorten"); nil != failErr {
        return false, failErr
    }

    return instance.Storage.Shorten(runtimeInstance, sessionId, ttl, options)
}

func (instance *doorFailingStorage) Admit(runtimeInstance containercontract.Runtime, sessionId string, account string, options sessioncontract.AdmitOptions) (sessioncontract.AdmitResult, error) {
    if failErr := instance.fail("Admit"); nil != failErr {
        return sessioncontract.AdmitResult{}, failErr
    }

    return instance.Storage.Admit(runtimeInstance, sessionId, account, options)
}

type failingDoorCase struct {
    door string
    call func(t *testing.T, manager *Manager, storage *doorFailingStorage, runtimeInstance containercontract.Runtime) error
}

func storedSessionUnder(t *testing.T, manager *Manager, account string) sessioncontract.Session {
    t.Helper()

    sessionInstance := mustSession(manager.NewSession(sessionRuntime()))
    sessionInstance.Set("user", "alice")

    if "" == account {
        if saveErr := manager.SaveSession(sessionRuntime(), sessionInstance); nil != saveErr {
            t.Fatalf("unexpected save error: %v", saveErr)
        }

        return sessionInstance
    }

    if admitErr := manager.AdmitSession(sessionRuntime(), sessionInstance, account); nil != admitErr {
        t.Fatalf("unexpected admit error: %v", admitErr)
    }

    return sessionInstance
}

func failingDoorCases() []failingDoorCase {
    return []failingDoorCase{
        {door: "Session", call: func(t *testing.T, manager *Manager, storage *doorFailingStorage, runtimeInstance containercontract.Runtime) error {
            stored := storedSessionUnder(t, manager, "")
            storage.failingDoor = "Load"
            _, loadErr := manager.Session(runtimeInstance, stored.Id())

            return loadErr
        }},
        {door: "NewSession", call: func(t *testing.T, manager *Manager, storage *doorFailingStorage, runtimeInstance containercontract.Runtime) error {
            storage.failingDoor = "Load"
            _, mintErr := manager.NewSession(runtimeInstance)

            return mintErr
        }},
        {door: "SaveSession", call: func(t *testing.T, manager *Manager, storage *doorFailingStorage, runtimeInstance containercontract.Runtime) error {
            sessionInstance := mustSession(manager.NewSession(sessionRuntime()))
            sessionInstance.Set("user", "alice")
            storage.failingDoor = "Save"

            return manager.SaveSession(runtimeInstance, sessionInstance)
        }},
        {door: "TouchSession", call: func(t *testing.T, manager *Manager, storage *doorFailingStorage, runtimeInstance containercontract.Runtime) error {
            stored := storedSessionUnder(t, manager, "")
            loaded := mustSession(manager.Session(sessionRuntime(), stored.Id()))
            storage.failingDoor = "Touch"
            _, touchErr := manager.TouchSession(runtimeInstance, loaded)

            return touchErr
        }},
        {door: "AdmitSession", call: func(t *testing.T, manager *Manager, storage *doorFailingStorage, runtimeInstance containercontract.Runtime) error {
            sessionInstance := mustSession(manager.NewSession(sessionRuntime()))
            storage.failingDoor = "Admit"

            return manager.AdmitSession(runtimeInstance, sessionInstance, "account-1")
        }},
        {door: "DeleteSession", call: func(t *testing.T, manager *Manager, storage *doorFailingStorage, runtimeInstance containercontract.Runtime) error {
            stored := storedSessionUnder(t, manager, "")
            storage.failingDoor = "Delete"

            return manager.DeleteSession(runtimeInstance, stored.Id())
        }},
        {door: "RegenerateSession", call: func(t *testing.T, manager *Manager, storage *doorFailingStorage, runtimeInstance containercontract.Runtime) error {
            stored := storedSessionUnder(t, manager, "")
            loaded := mustSession(manager.Session(sessionRuntime(), stored.Id()))
            storage.failingDoor = "Delete"
            _, regenerateErr := manager.RegenerateSession(runtimeInstance, loaded)

            return regenerateErr
        }},
    }
}

func evictionFenceCase() failingDoorCase {
    return failingDoorCase{door: "the eviction fence", call: func(t *testing.T, manager *Manager, storage *doorFailingStorage, runtimeInstance containercontract.Runtime) error {
        storedSessionUnder(t, manager, "account-1")
        newer := mustSession(manager.NewSession(sessionRuntime()))
        storage.failingDoor = "Delete"

        return manager.AdmitSession(runtimeInstance, newer, "account-1")
    }}
}

func newDoorFailingManager(failure error) (*Manager, *doorFailingStorage) {
    frozenClock := conformanceClock()
    storage := &doorFailingStorage{Storage: NewInMemoryStorage(InMemoryStorageConfig{Clock: frozenClock}), failure: failure}
    manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(time.Hour), Clock: frozenClock, SlidingExpiry: true, MaxSessionsPerAccount: bound.Of(1)})

    return manager, storage
}

func TestManager_ADeterministicStorageRefusalIsHandedOnUnmarkedOnEveryDoor(t *testing.T) {
    refusal := errors.New("the storage refuses the value")

    for _, doorCase := range append(failingDoorCases(), evictionFenceCase()) {
        t.Run(doorCase.door, func(t *testing.T) {
            manager, storage := newDoorFailingManager(refusal)

            doorErr := doorCase.call(t, manager, storage, sessionRuntime())
            if nil == doorErr || false == exception.ChainIs(doorErr, refusal) {
                t.Fatalf("expected the refusal in the chain, got %v", doorErr)
            }

            if true == exception.IsInfrastructureFailure(doorErr) {
                t.Fatalf("expected the refusal handed on unmarked, got %v", doorErr)
            }
        })
    }
}

func TestManager_AStorageOutageKeepsItsMarkOnEveryDoor(t *testing.T) {
    outage := errors.New("the store did not answer")

    for _, doorCase := range append(failingDoorCases(), evictionFenceCase()) {
        t.Run(doorCase.door, func(t *testing.T) {
            manager, storage := newDoorFailingManager(exception.MarkInfrastructureFailure(outage))

            assertMarkedStorageError(t, doorCase.call(t, manager, storage, sessionRuntime()), outage)
        })
    }
}

func TestManager_AStorageErrorUnderADoneContextIsMarked(t *testing.T) {
    for _, doorCase := range failingDoorCases() {
        t.Run(doorCase.door, func(t *testing.T) {
            manager, storage := newDoorFailingManager(context.Canceled)

            ctx, cancel := context.WithCancel(context.Background())
            defer cancel()
            storage.cancel = cancel

            assertMarkedStorageError(t, doorCase.call(t, manager, storage, sessionRuntimeUnder(ctx)), context.Canceled)
        })
    }
}

func loggedSessionRuntime(t *testing.T) (containercontract.Runtime, *recordingJournalLogger) {
    t.Helper()

    logger := &recordingJournalLogger{}
    serviceContainer := container.NewContainer(container.ContainerConfig{})
    registerErr := serviceContainer.Register(
        logging.ServiceLogger,
        func(resolver containercontract.Resolver) (loggingcontract.Logger, error) {
            return logger, nil
        },
        container.RegisterOptions{},
    )
    if nil != registerErr {
        t.Fatalf("unexpected logger register error: %v", registerErr)
    }

    return runtime.NewRun(context.Background(), serviceContainer.NewScope()), logger
}

func (instance *recordingJournalLogger) count(level string, message string) int {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    count := 0
    for _, record := range instance.records {
        if level == record.level && message == record.message {
            count++
        }
    }

    return count
}

func storedEntryValues(t *testing.T, storage sessioncontract.Storage, sessionId string) map[string]any {
    t.Helper()

    loadResult, loadErr := storage.Load(sessionRuntime(), sessionId, sessioncontract.LoadOptions{})
    exists := loadResult.Found
    data := loadResult.Values
    if nil != loadErr || false == exists {
        t.Fatalf("expected %s stored, got %t (%v)", sessionId, exists, loadErr)
    }

    return data
}

func requireNotStored(t *testing.T, storage sessioncontract.Storage, sessionId string) {
    t.Helper()

    if loadResult, loadErr := storage.Load(sessionRuntime(), sessionId, sessioncontract.LoadOptions{}); nil != loadErr || true == loadResult.Found {
        t.Fatalf("expected %s not stored, got %t (%v)", sessionId, loadResult.Found, loadErr)
    }
}

func savedSession(t *testing.T, manager *Manager, runtimeInstance containercontract.Runtime) sessioncontract.Session {
    t.Helper()

    sessionInstance := mustSession(manager.NewSession(runtimeInstance))
    sessionInstance.Set("user", "alice")

    if saveErr := manager.SaveSession(runtimeInstance, sessionInstance); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    return sessionInstance
}

func signedInSession(t *testing.T, manager *Manager, runtimeInstance containercontract.Runtime, account string) sessioncontract.Session {
    t.Helper()

    sessionInstance := mustSession(manager.NewSession(runtimeInstance))
    sessionInstance.Set("user", account)

    if admitErr := manager.AdmitSession(runtimeInstance, sessionInstance, account); nil != admitErr {
        t.Fatalf("unexpected admit error: %v", admitErr)
    }

    return sessionInstance
}

func rememberedSession(t *testing.T, manager *Manager, ttl time.Duration) sessioncontract.Session {
    t.Helper()

    sessionInstance := mustSession(manager.NewSession(sessionRuntime()))
    sessionInstance.Set("user", "alice")

    if ttlErr := manager.SetSessionTtl(sessionInstance, bound.Of(ttl)); nil != ttlErr {
        t.Fatalf("unexpected ttl error: %v", ttlErr)
    }

    if saveErr := manager.SaveSession(sessionRuntime(), sessionInstance); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    return sessionInstance
}

func TestManager_SaveSession_WritesTheInstantOfTheSaveAndOfTheTouchAndSessionTakesItOutOfTheValues(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        frozenClock := conformanceClock()
        storage := factory(t, frozenClock)
        manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(time.Hour), Clock: frozenClock, SlidingExpiry: true})

        saved := savedSession(t, manager, sessionRuntime())
        savedAt := formatSessionInstant(frozenClock.Now())

        if savedAt != storedEntryValues(t, storage, saved.Id())[SessionKeyWrittenAt] {
            t.Fatalf("expected the instant of the save stored, got %v", storedEntryValues(t, storage, saved.Id()))
        }

        frozenClock.Advance(40 * time.Minute)

        loaded := mustSession(manager.Session(sessionRuntime(), saved.Id()))
        if true == loaded.Has(SessionKeyWrittenAt) {
            t.Fatalf("expected the instant taken out of the values, got %v", loaded.All())
        }

        if wrote, touchErr := manager.TouchSession(sessionRuntime(), loaded); nil != touchErr || false == wrote {
            t.Fatalf("expected the touch to write, got %t (%v)", wrote, touchErr)
        }

        if formatSessionInstant(frozenClock.Now()) != storedEntryValues(t, storage, saved.Id())[SessionKeyWrittenAt] {
            t.Fatalf("expected a touch to store the instant of the touch, got %v", storedEntryValues(t, storage, saved.Id()))
        }
    })
}

func assertSaveRefusesTheReservedKey(t *testing.T, reservedKey string) {
    t.Helper()

    manager := NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{Ttl: bound.Of(time.Hour)})

    sessionInstance := mustSession(manager.NewSession(sessionRuntime()))
    sessionInstance.Set(reservedKey, "2026-03-01T12:00:00Z")

    saveErr := manager.SaveSession(sessionRuntime(), sessionInstance)
    if nil == saveErr || reservedKey != exception.LogContext(saveErr, exception.LogContextOptions{})["key"] {
        t.Fatalf("expected the save refused naming %s, got %v", reservedKey, saveErr)
    }
}

func TestManager_SaveSession_RefusesAValueUnderTheWrittenAtKey(t *testing.T) {
    assertSaveRefusesTheReservedKey(t, SessionKeyWrittenAt)
}

func TestManager_SaveSession_RefusesAValueUnderTheSignedInAtKey(t *testing.T) {
    assertSaveRefusesTheReservedKey(t, SessionKeySignedInAt)
}

func newLoweredMaximumManagers(storage sessioncontract.Storage, frozenClock *clock.FrozenClock) (*Manager, *Manager) {
    remembering := NewManager(storage, ManagerConfig{Ttl: bound.Of(time.Hour), Clock: frozenClock, MaxSessionTtl: bound.Of(720 * time.Hour)})
    lowered := NewManager(storage, ManagerConfig{Ttl: bound.Of(time.Hour), Clock: frozenClock, MaxSessionTtl: bound.Of(48 * time.Hour)})

    return remembering, lowered
}

func TestManager_Session_ALoweredMaximumCountsFromTheLastSaveNotFromTheRead(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        frozenClock := conformanceClock()
        storage := factory(t, frozenClock)
        remembering, lowered := newLoweredMaximumManagers(storage, frozenClock)

        remembered := rememberedSession(t, remembering, 720*time.Hour)

        frozenClock.Advance(40 * time.Hour)
        mustSession(lowered.Session(sessionRuntime(), remembered.Id()))

        frozenClock.Advance(8*time.Hour + time.Second)

        if gone, _ := lowered.Session(sessionRuntime(), remembered.Id()); nil != gone {
            t.Fatal("expected the entry gone 48h after its last save, not 48h after its first read")
        }
    })
}

func TestManager_Session_AnEntrySavedLongerAgoThanTheLoweredMaximumEndsAtItsFirstRead(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        frozenClock := conformanceClock()
        storage := factory(t, frozenClock)
        remembering, lowered := newLoweredMaximumManagers(storage, frozenClock)
        loggedRuntime, logger := loggedSessionRuntime(t)

        remembered := rememberedSession(t, remembering, 720*time.Hour)

        frozenClock.Advance(71 * time.Hour)
        held := mustSession(remembering.Session(sessionRuntime(), remembered.Id()))

        frozenClock.Advance(time.Hour)

        sessionInstance, loadErr := lowered.Session(loggedRuntime, remembered.Id())
        if nil != sessionInstance || nil != loadErr {
            t.Fatalf("expected no session and no error, got %v, %v", sessionInstance, loadErr)
        }

        requireNotStored(t, storage, remembered.Id())

        held.Set("cart", "one line")
        if saveErr := lowered.SaveSession(sessionRuntime(), held); false == exception.ChainIs(saveErr, ErrSessionDeleted) {
            t.Fatalf("expected the held copy's save refused as deleted, got %v", saveErr)
        }

        if 1 != logger.count("info", "the session ended at the lowered maximum session ttl") {
            t.Fatalf("expected one info record, got %+v", logger.records)
        }
    })
}

func seedRememberedEntry(t *testing.T, storage sessioncontract.Storage, writtenAt any) string {
    t.Helper()

    sessionId := "0123456789abcdef0123456789abcdef"
    values := map[string]any{SessionKeyTtl: "720h0m0s", "userId": "u-1"}
    if nil != writtenAt {
        values[SessionKeyWrittenAt] = writtenAt
    }

    if saveErr := storage.Save(sessionRuntime(), sessionId, values, bound.Of(720*time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    return sessionId
}

func TestManager_Session_AnEntryWithoutTheWrittenAtKeyIsShortenedFromTheRead(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        frozenClock := conformanceClock()
        storage := factory(t, frozenClock)
        _, lowered := newLoweredMaximumManagers(storage, frozenClock)

        sessionId := seedRememberedEntry(t, storage, nil)

        frozenClock.Advance(100 * time.Hour)
        mustSession(lowered.Session(sessionRuntime(), sessionId))

        frozenClock.Advance(47 * time.Hour)
        mustSession(lowered.Session(sessionRuntime(), sessionId))

        frozenClock.Advance(time.Hour + time.Second)
        if gone, _ := lowered.Session(sessionRuntime(), sessionId); nil != gone {
            t.Fatal("expected the entry without the key gone 48h after its first read")
        }
    })
}

func TestManager_Session_AWrittenAtAheadOfTheClockNeverLengthens(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        frozenClock := conformanceClock()
        storage := factory(t, frozenClock)
        _, lowered := newLoweredMaximumManagers(storage, frozenClock)

        sessionId := seedRememberedEntry(t, storage, formatSessionInstant(frozenClock.Now().Add(100*time.Hour)))

        mustSession(lowered.Session(sessionRuntime(), sessionId))

        frozenClock.Advance(48*time.Hour + time.Second)
        if gone, _ := lowered.Session(sessionRuntime(), sessionId); nil != gone {
            t.Fatal("expected an instant ahead of the clock to count from the read, never past the maximum")
        }
    })
}

func TestManager_Session_AnUnreadableWrittenAtIsReadAsAbsent(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        frozenClock := conformanceClock()
        storage := factory(t, frozenClock)
        _, lowered := newLoweredMaximumManagers(storage, frozenClock)

        sessionId := seedRememberedEntry(t, storage, "not an instant")

        loaded := mustSession(lowered.Session(sessionRuntime(), sessionId))
        if true == loaded.Has(SessionKeyWrittenAt) {
            t.Fatalf("expected the unreadable key taken out of the values, got %v", loaded.All())
        }

        frozenClock.Advance(47 * time.Hour)
        mustSession(lowered.Session(sessionRuntime(), sessionId))

        frozenClock.Advance(time.Hour + time.Second)
        if gone, _ := lowered.Session(sessionRuntime(), sessionId); nil != gone {
            t.Fatal("expected the entry gone 48h after its first read")
        }
    })
}

func newLifetimeManager(storage sessioncontract.Storage, frozenClock *clock.FrozenClock, ttl time.Duration, lifetime bound.Duration) *Manager {
    return NewManager(storage, ManagerConfig{Ttl: bound.Of(ttl), Clock: frozenClock, SlidingExpiry: true, AbsoluteLifetime: lifetime})
}

func TestManager_AdmitSession_StampsTheSignInAndSaveSessionStoresIt(t *testing.T) {
    for _, lifetime := range []bound.Duration{{}, bound.Of(8 * time.Hour)} {
        frozenClock := conformanceClock()
        storage := NewInMemoryStorage(InMemoryStorageConfig{Clock: frozenClock})
        manager := newLifetimeManager(storage, frozenClock, time.Hour, lifetime)

        signedIn := signedInSession(t, manager, sessionRuntime(), "account-1")

        if signedInAt, hasSignedInAt := signedIn.(*Session).SignedInAt(); false == hasSignedInAt || false == signedInAt.Equal(frozenClock.Now()) {
            t.Fatalf("lifetime %s: expected the sign-in stamped, got %v %t", lifetime, signedInAt, hasSignedInAt)
        }

        if formatSessionInstant(frozenClock.Now()) != storedEntryValues(t, storage, signedIn.Id())[SessionKeySignedInAt] {
            t.Fatalf("lifetime %s: expected the sign-in stored, got %v", lifetime, storedEntryValues(t, storage, signedIn.Id()))
        }

        loaded := mustSession(manager.Session(sessionRuntime(), signedIn.Id()))
        if true == loaded.Has(SessionKeySignedInAt) {
            t.Fatalf("lifetime %s: expected the sign-in taken out of the values, got %v", lifetime, loaded.All())
        }

        if signedInAt, _ := loaded.(*Session).SignedInAt(); false == signedInAt.Equal(frozenClock.Now()) {
            t.Fatalf("lifetime %s: expected the loaded session to answer its sign-in, got %v", lifetime, signedInAt)
        }
    }
}

func TestManager_Session_AReadPastTheAbsoluteLifetimeAnswersNoSessionAndRemovesTheEntry(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        frozenClock := conformanceClock()
        storage := factory(t, frozenClock)
        manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(time.Hour), TouchInterval: bound.Of(20 * time.Minute), Clock: frozenClock, SlidingExpiry: true, AbsoluteLifetime: bound.Of(8 * time.Hour)})
        loggedRuntime, logger := loggedSessionRuntime(t)

        signedIn := signedInSession(t, manager, loggedRuntime, "account-1")

        for range 15 {
            frozenClock.Advance(30 * time.Minute)
            loaded := mustSession(manager.Session(loggedRuntime, signedIn.Id()))
            if _, touchErr := manager.TouchSession(loggedRuntime, loaded); nil != touchErr {
                t.Fatalf("unexpected touch error: %v", touchErr)
            }
        }

        frozenClock.Advance(30*time.Minute - time.Second)
        held := mustSession(manager.Session(loggedRuntime, signedIn.Id()))
        if nil == held {
            t.Fatal("expected the session alive a second before its absolute lifetime")
        }

        frozenClock.Advance(time.Second)

        sessionInstance, loadErr := manager.Session(loggedRuntime, signedIn.Id())
        if nil != sessionInstance || nil != loadErr {
            t.Fatalf("expected no session and no error at the absolute lifetime, got %v, %v", sessionInstance, loadErr)
        }

        requireNotStored(t, storage, signedIn.Id())

        frozenClock.Advance(time.Second)
        held.Set("cart", "one line")
        saveErr := manager.SaveSession(loggedRuntime, held)
        if false == exception.ChainIs(saveErr, ErrSessionDeleted) || false == exception.ChainIs(saveErr, ErrSessionAbsoluteLifetimeReached) {
            t.Fatalf("expected the held copy's save refused as deleted at its absolute lifetime, got %v", saveErr)
        }

        unbounded := NewManager(storage, ManagerConfig{Ttl: bound.Of(24 * time.Hour), Clock: frozenClock})
        storedBeforeTheLifetime := signedInSession(t, unbounded, sessionRuntime(), "account-2")

        frozenClock.Advance(8 * time.Hour)

        sessionInstance, loadErr = manager.Session(loggedRuntime, storedBeforeTheLifetime.Id())
        if nil != sessionInstance || nil != loadErr {
            t.Fatalf("expected no session and no error for an entry the store still holds past the lifetime, got %v, %v", sessionInstance, loadErr)
        }

        requireNotStored(t, storage, storedBeforeTheLifetime.Id())

        if 1 != logger.count("info", "the session reached its absolute lifetime") {
            t.Fatalf("expected one info record, got %+v", logger.records)
        }
    })
}

func TestManager_Session_AFailedRemovalAtTheAbsoluteLifetimeStillAnswersNoSession(t *testing.T) {
    frozenClock := conformanceClock()
    storage := &doorFailingStorage{Storage: NewInMemoryStorage(InMemoryStorageConfig{Clock: frozenClock}), failure: exception.MarkInfrastructureFailure(errors.New("the store did not answer"))}
    unbounded := NewManager(storage, ManagerConfig{Ttl: bound.Of(24 * time.Hour), Clock: frozenClock})
    manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(24 * time.Hour), Clock: frozenClock, AbsoluteLifetime: bound.Of(8 * time.Hour)})
    loggedRuntime, logger := loggedSessionRuntime(t)

    signedIn := signedInSession(t, unbounded, sessionRuntime(), "account-1")

    frozenClock.Advance(8 * time.Hour)
    storage.failingDoor = "Delete"

    sessionInstance, loadErr := manager.Session(loggedRuntime, signedIn.Id())
    if nil != sessionInstance || nil != loadErr {
        t.Fatalf("expected no session and no error beside a failed removal, got %v, %v", sessionInstance, loadErr)
    }

    if 1 != logger.count("warning", "the session reached its absolute lifetime and could not be removed") {
        t.Fatalf("expected one warning, got %+v", logger.records)
    }
}

func TestManager_SaveSession_TheStoredExpiryNeverPassesTheAbsoluteEnd(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        frozenClock := conformanceClock()
        storage := factory(t, frozenClock)
        manager := newLifetimeManager(storage, frozenClock, 24*time.Hour, bound.Of(8*time.Hour))

        signedIn := signedInSession(t, manager, sessionRuntime(), "account-1")

        frozenClock.Advance(7 * time.Hour)
        loaded := mustSession(manager.Session(sessionRuntime(), signedIn.Id()))
        loaded.Set("cart", "one line")
        if saveErr := manager.SaveSession(sessionRuntime(), loaded); nil != saveErr {
            t.Fatalf("unexpected save error: %v", saveErr)
        }

        if storedTtl, _ := loaded.(*Session).StoredTtl().Value(); time.Hour != storedTtl {
            t.Fatalf("expected the save stored under what is left of the lifetime, got %s", storedTtl)
        }

        frozenClock.Advance(time.Hour + time.Second)
        requireNotStored(t, storage, signedIn.Id())
    })
}

type touchRecordingStorage struct {
    sessioncontract.Storage
    touchTtls      []bound.Duration
    touchIntervals []bound.Duration
    saves          int
    admissions     int
}

func (instance *touchRecordingStorage) Save(runtimeInstance containercontract.Runtime, sessionId string, data map[string]any, ttl bound.Duration, options sessioncontract.SaveOptions) error {
    instance.saves++

    return instance.Storage.Save(runtimeInstance, sessionId, data, ttl, options)
}

func (instance *touchRecordingStorage) Touch(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.TouchOptions) (bool, error) {
    instance.touchTtls = append(instance.touchTtls, ttl)
    instance.touchIntervals = append(instance.touchIntervals, options.Interval)

    return instance.Storage.Touch(runtimeInstance, sessionId, ttl, options)
}

func (instance *touchRecordingStorage) Admit(runtimeInstance containercontract.Runtime, sessionId string, account string, options sessioncontract.AdmitOptions) (sessioncontract.AdmitResult, error) {
    instance.admissions++

    return instance.Storage.Admit(runtimeInstance, sessionId, account, options)
}

func TestManager_TouchSession_SlidesUpToTheAbsoluteEndAndNeverPastIt(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        frozenClock := conformanceClock()
        storage := &touchRecordingStorage{Storage: factory(t, frozenClock)}
        manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(time.Hour), TouchInterval: bound.Of(30 * time.Minute), Clock: frozenClock, SlidingExpiry: true, AbsoluteLifetime: bound.Of(8 * time.Hour)})

        signedIn := signedInSession(t, manager, sessionRuntime(), "account-1")
        absoluteEnd := frozenClock.Now().Add(8 * time.Hour)

        for range 47 {
            frozenClock.Advance(10 * time.Minute)

            loaded := mustSession(manager.Session(sessionRuntime(), signedIn.Id()))
            if nil == loaded {
                t.Fatalf("expected the session alive at %s", frozenClock.Now())
            }

            storage.touchTtls = nil
            if _, touchErr := manager.TouchSession(sessionRuntime(), loaded); nil != touchErr {
                t.Fatalf("unexpected touch error: %v", touchErr)
            }

            for _, touchTtl := range storage.touchTtls {
                if ttl, _ := touchTtl.Value(); frozenClock.Now().Add(ttl).After(absoluteEnd.Add(time.Second)) {
                    t.Fatalf("expected no touch past the absolute end, got %s at %s", ttl, frozenClock.Now())
                }
            }
        }

        frozenClock.Advance(10*time.Minute + time.Second)
        requireNotStored(t, storage, signedIn.Id())
    })
}

func TestManager_AdmitSession_AReLoginRestartsTheLifetime(t *testing.T) {
    frozenClock := conformanceClock()
    storage := NewInMemoryStorage(InMemoryStorageConfig{Clock: frozenClock})
    manager := newLifetimeManager(storage, frozenClock, 24*time.Hour, bound.Of(8*time.Hour))

    signedIn := signedInSession(t, manager, sessionRuntime(), "account-1")

    frozenClock.Advance(5 * time.Hour)
    loaded := mustSession(manager.Session(sessionRuntime(), signedIn.Id()))
    if admitErr := manager.AdmitSession(sessionRuntime(), loaded, "account-1"); nil != admitErr {
        t.Fatalf("unexpected admit error: %v", admitErr)
    }

    if signedInAt, _ := loaded.(*Session).SignedInAt(); false == signedInAt.Equal(frozenClock.Now()) {
        t.Fatalf("expected the second sign-in stamped, got %v", signedInAt)
    }

    frozenClock.Advance(5 * time.Hour)
    if alive := mustSession(manager.Session(sessionRuntime(), signedIn.Id())); nil == alive {
        t.Fatal("expected the lifetime counted from the second sign-in")
    }
}

func TestManager_RegenerateSession_CarriesTheSignInInstant(t *testing.T) {
    frozenClock := conformanceClock()
    storage := NewInMemoryStorage(InMemoryStorageConfig{Clock: frozenClock})
    manager := newLifetimeManager(storage, frozenClock, 24*time.Hour, bound.Of(8*time.Hour))

    signedIn := signedInSession(t, manager, sessionRuntime(), "account-1")
    signInText := formatSessionInstant(frozenClock.Now())

    frozenClock.Advance(time.Hour)
    loaded := mustSession(manager.Session(sessionRuntime(), signedIn.Id()))

    rotated, regenerateErr := manager.RegenerateSession(sessionRuntime(), loaded)
    if nil != regenerateErr {
        t.Fatalf("unexpected regenerate error: %v", regenerateErr)
    }

    if saveErr := manager.SaveSession(sessionRuntime(), rotated); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    if signInText != storedEntryValues(t, storage, rotated.Id())[SessionKeySignedInAt] {
        t.Fatalf("expected the rotation to carry the sign-in, got %v", storedEntryValues(t, storage, rotated.Id()))
    }
}

func seedPendingEntry(t *testing.T, storage sessioncontract.Storage, sessionId string, account string, signedInAt any) {
    t.Helper()

    values := map[string]any{SessionKeyAccount: account, SessionKeyAdmissionPending: true, "user": account}
    if nil != signedInAt {
        values[SessionKeySignedInAt] = signedInAt
    }

    if saveErr := storage.Save(sessionRuntime(), sessionId, values, bound.Of(24*time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }
}

func TestManager_SaveSession_ARecoveredAdmissionDoesNotRestartTheLifetime(t *testing.T) {
    frozenClock := conformanceClock()
    storage := NewInMemoryStorage(InMemoryStorageConfig{Clock: frozenClock})
    manager := newLifetimeManager(storage, frozenClock, 24*time.Hour, bound.Of(8*time.Hour))

    signInText := formatSessionInstant(frozenClock.Now().Add(-time.Hour))
    seedPendingEntry(t, storage, "0123456789abcdef0123456789abcdef", "account-1", signInText)

    loaded := mustSession(manager.Session(sessionRuntime(), "0123456789abcdef0123456789abcdef"))
    loaded.Set("cart", "one line")
    if saveErr := manager.SaveSession(sessionRuntime(), loaded); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    if signInText != storedEntryValues(t, storage, loaded.Id())[SessionKeySignedInAt] {
        t.Fatalf("expected the recovered admission to keep the sign-in, got %v", storedEntryValues(t, storage, loaded.Id()))
    }
}

func TestManager_Session_ASessionWithoutAnAccountIsNotBoundByTheAbsoluteLifetime(t *testing.T) {
    frozenClock := conformanceClock()
    storage := NewInMemoryStorage(InMemoryStorageConfig{Clock: frozenClock})
    manager := newLifetimeManager(storage, frozenClock, 24*time.Hour, bound.Of(time.Hour))

    anonymous := savedSession(t, manager, sessionRuntime())

    frozenClock.Advance(2 * time.Hour)
    if alive := mustSession(manager.Session(sessionRuntime(), anonymous.Id())); nil == alive {
        t.Fatal("expected a session without an account not bound by the absolute lifetime")
    }

    if _, hasSignedInAt := storedEntryValues(t, storage, anonymous.Id())[SessionKeySignedInAt]; true == hasSignedInAt {
        t.Fatal("expected no sign-in stored for a session without an account")
    }
}

func TestManager_Session_AnAccountWithoutASignInInstantIsStampedAtItsNextSave(t *testing.T) {
    frozenClock := conformanceClock()
    storage := NewInMemoryStorage(InMemoryStorageConfig{Clock: frozenClock})
    manager := newLifetimeManager(storage, frozenClock, 24*time.Hour, bound.Of(8*time.Hour))

    sessionId := "0123456789abcdef0123456789abcdef"
    if saveErr := storage.Save(sessionRuntime(), sessionId, map[string]any{SessionKeyAccount: "account-1", "user": "alice"}, bound.Of(24*time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    frozenClock.Advance(10 * time.Hour)

    loaded := mustSession(manager.Session(sessionRuntime(), sessionId))
    if nil == loaded {
        t.Fatal("expected an account without a sign-in instant not bound before its next save")
    }

    loaded.Set("cart", "one line")
    if saveErr := manager.SaveSession(sessionRuntime(), loaded); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    if formatSessionInstant(frozenClock.Now()) != storedEntryValues(t, storage, sessionId)[SessionKeySignedInAt] {
        t.Fatalf("expected the save to stamp its own instant, got %v", storedEntryValues(t, storage, sessionId))
    }

    frozenClock.Advance(8 * time.Hour)
    if gone, _ := manager.Session(sessionRuntime(), sessionId); nil != gone {
        t.Fatal("expected the session bound from the save that stamped it")
    }
}

func TestNewManager_RefusesAMaxSessionTtlAboveTheAbsoluteLifetimeNamingBoth(t *testing.T) {
    for _, maxSessionTtl := range []bound.Duration{bound.Of(720 * time.Hour), bound.UnlimitedDuration()} {
        assertSessionFieldPanic(t, "the maximum session ttl is above the absolute lifetime", "ManagerConfig.MaxSessionTtl", func() {
            NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{Ttl: bound.Of(time.Hour), MaxSessionTtl: maxSessionTtl, AbsoluteLifetime: bound.Of(8 * time.Hour)})
        })
    }

    func() {
        defer func() {
            recoveredErr, _ := recover().(error)
            if "ManagerConfig.AbsoluteLifetime" != exception.LogContext(recoveredErr, exception.LogContextOptions{})["lifetimeField"] {
                t.Fatalf("expected the refusal to name the lifetime field, got %v", recoveredErr)
            }
        }()

        NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{Ttl: bound.Of(time.Hour), MaxSessionTtl: bound.Of(9 * time.Hour), AbsoluteLifetime: bound.Of(8 * time.Hour)})
    }()

    NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{Ttl: bound.Of(time.Hour), MaxSessionTtl: bound.Of(8 * time.Hour), AbsoluteLifetime: bound.Of(8 * time.Hour)})
}

func TestNewManager_AdmitsAnAbsoluteLifetimeBelowTheTtl(t *testing.T) {
    manager := NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{Ttl: bound.Of(24 * time.Hour), SlidingExpiry: true, TouchInterval: bound.Of(2 * time.Hour), AbsoluteLifetime: bound.Of(time.Hour)})

    if lifetime := manager.absoluteLifetime; true == lifetime.Unlimited || time.Hour != lifetime.Value {
        t.Fatalf("expected the lifetime below the ttl admitted, got %+v", lifetime)
    }
}

func TestNewManager_AnAbsentAbsoluteLifetimeIsUnlimited(t *testing.T) {
    manager := NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{Ttl: bound.Of(time.Hour), MaxSessionTtl: bound.UnlimitedDuration()})

    if false == manager.absoluteLifetime.Unlimited {
        t.Fatalf("expected an absent lifetime unlimited, got %+v", manager.absoluteLifetime)
    }
}

func TestNewManager_RefusesAnAbsoluteLifetimeBelowASecond(t *testing.T) {
    assertSessionFieldPanic(t, "the limit is below its minimum", "ManagerConfig.AbsoluteLifetime", func() {
        NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{Ttl: bound.Of(time.Hour), AbsoluteLifetime: bound.Of(time.Millisecond)})
    })
}

func newPendingRecoveryFixture(t *testing.T, factory storageFactory, slidingExpiry bool) (*Manager, *touchRecordingStorage, *clock.FrozenClock, sessioncontract.Session) {
    t.Helper()

    frozenClock := conformanceClock()
    storage := &touchRecordingStorage{Storage: factory(t, frozenClock)}
    manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(24 * time.Hour), Clock: frozenClock, SlidingExpiry: slidingExpiry, MaxSessionsPerAccount: bound.Of(1)})

    older := signedInSession(t, manager, sessionRuntime(), "account-1")

    frozenClock.Advance(time.Minute)
    seedPendingEntry(t, storage.Storage, "0123456789abcdef0123456789abcdef", "account-1", nil)

    storage.saves = 0
    storage.admissions = 0
    storage.touchTtls = nil

    return manager, storage, frozenClock, older
}

func assertPendingEntryAdmittedByTheTouch(t *testing.T, manager *Manager, storage *touchRecordingStorage, older sessioncontract.Session) {
    t.Helper()

    pendingId := "0123456789abcdef0123456789abcdef"

    loaded := mustSession(manager.Session(sessionRuntime(), pendingId))
    for range 2 {
        if _, touchErr := manager.TouchSession(sessionRuntime(), loaded); nil != touchErr {
            t.Fatalf("unexpected touch error: %v", touchErr)
        }
    }

    if 1 != storage.admissions || 0 != storage.saves {
        t.Fatalf("expected one admission and no save, got %d admissions and %d saves", storage.admissions, storage.saves)
    }

    requireNotStored(t, storage, older.Id())

    if _, marked := storedEntryValues(t, storage, pendingId)[SessionKeyAdmissionPending]; true == marked {
        t.Fatalf("expected the admission to take the stored mark out, got %v", storedEntryValues(t, storage, pendingId))
    }

    /* the next read-only request owes nothing, so it runs no admission */
    reloaded := mustSession(manager.Session(sessionRuntime(), pendingId))
    if true == AdmissionOwed(reloaded) {
        t.Fatal("expected a later read to owe no admission")
    }

    if _, touchErr := manager.TouchSession(sessionRuntime(), reloaded); nil != touchErr || 1 != storage.admissions {
        t.Fatalf("expected no second admission, got %d admissions and %v", storage.admissions, touchErr)
    }

    signedInSession(t, manager, sessionRuntime(), "account-1")
    requireNotStored(t, storage, pendingId)
}

func TestManager_TouchSession_AdmitsAnEntrySavedAndNeverAdmitted(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        manager, storage, _, older := newPendingRecoveryFixture(t, factory, true)

        assertPendingEntryAdmittedByTheTouch(t, manager, storage, older)
    })
}

func TestManager_TouchSession_RecoversTheAdmissionWithSlidingOff(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        manager, storage, _, older := newPendingRecoveryFixture(t, factory, false)

        assertPendingEntryAdmittedByTheTouch(t, manager, storage, older)

        if 0 != len(storage.touchTtls) {
            t.Fatalf("expected no touch with sliding off, got %v", storage.touchTtls)
        }
    })
}

func TestManager_SaveSession_ARecoveredAdmissionOfAnEntryThatLapsedSinceTheLoadIsSettledAfterTheWrite(t *testing.T) {
    frozenClock := conformanceClock()
    storage := NewInMemoryStorage(InMemoryStorageConfig{Clock: frozenClock})
    manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(24 * time.Hour), Clock: frozenClock, MaxSessionsPerAccount: bound.Of(1), TombstoneRetention: bound.Of(48 * time.Hour)})

    pendingId := "0123456789abcdef0123456789abcdef"
    seedPendingEntry(t, storage, pendingId, "account-1", nil)

    loaded := mustSession(manager.Session(sessionRuntime(), pendingId))
    frozenClock.Advance(25 * time.Hour)

    loaded.Set("cart", "one line")
    if saveErr := manager.SaveSession(sessionRuntime(), loaded); nil != saveErr {
        t.Fatalf("expected the lapsed entry written back and admitted, got %v", saveErr)
    }

    if _, pending := storedEntryValues(t, storage, pendingId)[SessionKeyAdmissionPending]; true == pending || true == AdmissionOwed(loaded) {
        t.Fatalf("expected the admission settled after the write, got %v", storedEntryValues(t, storage, pendingId))
    }
}

func TestManager_TouchSession_AFailedRecoveredAdmissionIsReturnedAndTriedAgainAtTheNextRead(t *testing.T) {
    frozenClock := conformanceClock()
    inner := NewInMemoryStorage(InMemoryStorageConfig{Clock: frozenClock})
    storage := &doorFailingStorage{Storage: inner, failure: exception.MarkInfrastructureFailure(errors.New("the store did not answer"))}
    manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(24 * time.Hour), Clock: frozenClock, MaxSessionsPerAccount: bound.Of(1)})

    older := signedInSession(t, manager, sessionRuntime(), "account-1")
    pendingId := "0123456789abcdef0123456789abcdef"
    seedPendingEntry(t, inner, pendingId, "account-1", nil)

    storage.failingDoor = "Admit"
    loaded := mustSession(manager.Session(sessionRuntime(), pendingId))
    if _, touchErr := manager.TouchSession(sessionRuntime(), loaded); false == exception.IsInfrastructureFailure(touchErr) {
        t.Fatalf("expected the failed admission returned, got %v", touchErr)
    }

    if false == AdmissionOwed(loaded) {
        t.Fatal("expected the admission still owed after it failed")
    }

    storage.failingDoor = ""
    reloaded := mustSession(manager.Session(sessionRuntime(), pendingId))
    if _, touchErr := manager.TouchSession(sessionRuntime(), reloaded); nil != touchErr {
        t.Fatalf("unexpected touch error: %v", touchErr)
    }

    requireNotStored(t, inner, older.Id())
}

func TestManager_TouchSession_ARecoveredAdmissionDoesNotRestartTheLifetime(t *testing.T) {
    frozenClock := conformanceClock()
    storage := NewInMemoryStorage(InMemoryStorageConfig{Clock: frozenClock})
    manager := newLifetimeManager(storage, frozenClock, 24*time.Hour, bound.Of(8*time.Hour))

    signedInAt := frozenClock.Now().Add(-time.Hour)
    seedPendingEntry(t, storage, "0123456789abcdef0123456789abcdef", "account-1", formatSessionInstant(signedInAt))

    loaded := mustSession(manager.Session(sessionRuntime(), "0123456789abcdef0123456789abcdef"))
    if _, touchErr := manager.TouchSession(sessionRuntime(), loaded); nil != touchErr {
        t.Fatalf("unexpected touch error: %v", touchErr)
    }

    if true == AdmissionOwed(loaded) {
        t.Fatal("expected the admission settled by the touch")
    }

    if instant, _ := loaded.(*Session).SignedInAt(); false == instant.Equal(signedInAt) {
        t.Fatalf("expected the recovered admission to keep the sign-in, got %v", instant)
    }
}

func storeClampedEntry(t *testing.T, storage sessioncontract.Storage, sessionId string, writtenAt time.Time, signedInAt time.Time) {
    t.Helper()

    values := map[string]any{
        SessionKeyTtl:        "720h0m0s",
        SessionKeyWrittenAt:  formatSessionInstant(writtenAt),
        SessionKeyAccount:    "account-1",
        SessionKeySignedInAt: formatSessionInstant(signedInAt),
        "user":               "account-1",
    }
    if saveErr := storage.Save(sessionRuntime(), sessionId, values, bound.Of(720*time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }
}

func TestManager_SaveSession_ACopyOfARotatedIdSavedPastTheOldLifetimeAnswersRotated(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        frozenClock := conformanceClock()
        storage := factory(t, frozenClock)
        manager := newLifetimeManager(storage, frozenClock, 24*time.Hour, bound.Of(8*time.Hour))

        signedIn := signedInSession(t, manager, sessionRuntime(), "account-1")

        frozenClock.Advance(7*time.Hour + 59*time.Minute)
        stale := mustSession(manager.Session(sessionRuntime(), signedIn.Id()))
        reLogin := mustSession(manager.Session(sessionRuntime(), signedIn.Id()))
        rotated, regenerateErr := manager.RegenerateSession(sessionRuntime(), reLogin)
        if nil != regenerateErr {
            t.Fatalf("unexpected regenerate error: %v", regenerateErr)
        }

        if admitErr := manager.AdmitSession(sessionRuntime(), rotated, "account-1"); nil != admitErr {
            t.Fatalf("unexpected admit error: %v", admitErr)
        }

        frozenClock.Advance(2 * time.Minute)

        for range 2 {
            stale.Set("cart", "one line")
            saveErr := manager.SaveSession(sessionRuntime(), stale)
            if false == exception.ChainIs(saveErr, ErrSessionRotated) || true == exception.ChainIs(saveErr, ErrSessionAbsoluteLifetimeReached) {
                t.Fatalf("expected the stale copy answered as rotated, got %v", saveErr)
            }
        }

        if alive := mustSession(manager.Session(sessionRuntime(), rotated.Id())); nil == alive {
            t.Fatal("expected the re-signed-in session alive")
        }
    })
}

func TestManager_SaveSession_EveryStaleCopySavedPastTheLifetimeAfterAReLoginElsewhereAnswersTheLifetime(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        frozenClock := conformanceClock()
        storage := factory(t, frozenClock)
        otherInstance := newLifetimeManager(storage, frozenClock, 24*time.Hour, bound.Of(8*time.Hour))
        manager := newLifetimeManager(storage, frozenClock, 24*time.Hour, bound.Of(8*time.Hour))

        signedIn := signedInSession(t, manager, sessionRuntime(), "account-1")

        frozenClock.Advance(7*time.Hour + 59*time.Minute)
        firstCopy := mustSession(manager.Session(sessionRuntime(), signedIn.Id()))
        secondCopy := mustSession(manager.Session(sessionRuntime(), signedIn.Id()))

        reLogin := mustSession(otherInstance.Session(sessionRuntime(), signedIn.Id()))
        rotated, regenerateErr := otherInstance.RegenerateSession(sessionRuntime(), reLogin)
        if nil != regenerateErr {
            t.Fatalf("unexpected regenerate error: %v", regenerateErr)
        }

        if admitErr := otherInstance.AdmitSession(sessionRuntime(), rotated, "account-1"); nil != admitErr {
            t.Fatalf("unexpected admit error: %v", admitErr)
        }

        frozenClock.Advance(2 * time.Minute)

        for index, stale := range []sessioncontract.Session{firstCopy, secondCopy} {
            stale.Set("cart", "one line")
            saveErr := manager.SaveSession(sessionRuntime(), stale)
            if false == exception.ChainIs(saveErr, ErrSessionDeleted) || false == exception.ChainIs(saveErr, ErrSessionAbsoluteLifetimeReached) {
                t.Fatalf("stale copy %d: expected the save refused at the absolute lifetime, got %v", index+1, saveErr)
            }
        }

        if alive := mustSession(otherInstance.Session(sessionRuntime(), rotated.Id())); nil == alive {
            t.Fatal("expected the re-signed-in session alive")
        }
    })
}

func TestManager_SaveSession_ACopySavedAfterASignOutBeforeTheLifetimeAnswersADeletionOnly(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        frozenClock := conformanceClock()
        storage := factory(t, frozenClock)
        manager := newLifetimeManager(storage, frozenClock, 24*time.Hour, bound.Of(8*time.Hour))

        signedIn := signedInSession(t, manager, sessionRuntime(), "account-1")

        frozenClock.Advance(7 * time.Hour)
        held := mustSession(manager.Session(sessionRuntime(), signedIn.Id()))
        if deleteErr := manager.DeleteSession(sessionRuntime(), signedIn.Id()); nil != deleteErr {
            t.Fatalf("unexpected delete error: %v", deleteErr)
        }

        held.Set("cart", "one line")
        saveErr := manager.SaveSession(sessionRuntime(), held)
        if false == exception.ChainIs(saveErr, ErrSessionDeleted) || true == exception.ChainIs(saveErr, ErrSessionAbsoluteLifetimeReached) || true == exception.ChainIs(saveErr, ErrSessionRotated) {
            t.Fatalf("expected the save after a sign-out answered as a deletion only, got %v", saveErr)
        }
    })
}

func TestManager_SaveSession_ASavePastTheAbsoluteLifetimeRemovesAndBuriesTheEntryAsADeletion(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        frozenClock := conformanceClock()
        storage := factory(t, frozenClock)
        unbounded := NewManager(storage, ManagerConfig{Ttl: bound.Of(24 * time.Hour), Clock: frozenClock})
        manager := newLifetimeManager(storage, frozenClock, 24*time.Hour, bound.Of(8*time.Hour))

        for _, pastTheEnd := range []time.Duration{0, time.Minute} {
            signedIn := signedInSession(t, unbounded, sessionRuntime(), "account-1")

            frozenClock.Advance(7 * time.Hour)
            held := mustSession(manager.Session(sessionRuntime(), signedIn.Id()))

            frozenClock.Advance(time.Hour + pastTheEnd)
            held.Set("cart", "one line")
            saveErr := manager.SaveSession(sessionRuntime(), held)
            if false == exception.ChainIs(saveErr, ErrSessionDeleted) || false == exception.ChainIs(saveErr, ErrSessionAbsoluteLifetimeReached) {
                t.Fatalf("%s past the end: expected the save refused at the absolute lifetime, got %v", pastTheEnd, saveErr)
            }

            requireNotStored(t, storage, signedIn.Id())

            if tombstoned, rotatedAway := manager.tombstoneStateOf(signedIn.Id()); false == tombstoned || true == rotatedAway {
                t.Fatalf("%s past the end: expected the id buried as a deletion, got %t %t", pastTheEnd, tombstoned, rotatedAway)
            }
        }
    })
}

func TestManager_Session_AReadPastTheAbsoluteLifetimeBuriesADeletion(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        frozenClock := conformanceClock()
        storage := factory(t, frozenClock)
        unbounded := NewManager(storage, ManagerConfig{Ttl: bound.Of(24 * time.Hour), Clock: frozenClock})
        manager := newLifetimeManager(storage, frozenClock, 24*time.Hour, bound.Of(8*time.Hour))

        signedIn := signedInSession(t, unbounded, sessionRuntime(), "account-1")
        frozenClock.Advance(8 * time.Hour)

        if ended := mustSession(manager.Session(sessionRuntime(), signedIn.Id())); nil != ended {
            t.Fatal("expected no session at the absolute lifetime")
        }

        if tombstoned, rotatedAway := manager.tombstoneStateOf(signedIn.Id()); false == tombstoned || true == rotatedAway {
            t.Fatalf("expected the id buried as a deletion, got %t %t", tombstoned, rotatedAway)
        }
    })
}

func TestManager_SaveSession_ASaveInTheLastSecondOfTheLifetimeStoresOneSecond(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        frozenClock := conformanceClock()
        storage := factory(t, frozenClock)
        manager := newLifetimeManager(storage, frozenClock, 24*time.Hour, bound.Of(8*time.Hour))

        signedIn := signedInSession(t, manager, sessionRuntime(), "account-1")

        frozenClock.Advance(8*time.Hour - 300*time.Millisecond)
        loaded := mustSession(manager.Session(sessionRuntime(), signedIn.Id()))
        loaded.Set("cart", "one line")
        if saveErr := manager.SaveSession(sessionRuntime(), loaded); nil != saveErr {
            t.Fatalf("unexpected save error in the last second: %v", saveErr)
        }

        if storedTtl, _ := loaded.(*Session).StoredTtl().Value(); time.Second != storedTtl {
            t.Fatalf("expected the storage's one second stored, got %s", storedTtl)
        }
    })
}

func TestManager_TouchSession_RecordsTheTtlItStored(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        frozenClock := conformanceClock()
        storage := factory(t, frozenClock)
        manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(time.Hour), TouchInterval: bound.Of(20 * time.Minute), Clock: frozenClock, SlidingExpiry: true, AbsoluteLifetime: bound.Of(8 * time.Hour)})

        signedIn := signedInSession(t, manager, sessionRuntime(), "account-1")

        touchAfter := func(advance time.Duration, expected time.Duration) {
            t.Helper()

            frozenClock.Advance(advance)
            loaded := mustSession(manager.Session(sessionRuntime(), signedIn.Id()))
            wrote, touchErr := manager.TouchSession(sessionRuntime(), loaded)
            if nil != touchErr || false == wrote {
                t.Fatalf("expected the touch to write, got %t %v", wrote, touchErr)
            }

            if storedTtl, _ := loaded.(*Session).StoredTtl().Value(); expected != storedTtl {
                t.Fatalf("expected %s recorded, got %s", expected, storedTtl)
            }
        }

        for range 13 {
            touchAfter(30*time.Minute, time.Hour)
        }

        touchAfter(50*time.Minute, 40*time.Minute)
    })
}

func TestManager_TouchSession_ACopyHeldPastTheAbsoluteLifetimeWritesNothing(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        frozenClock := conformanceClock()
        storage := factory(t, frozenClock)
        unbounded := NewManager(storage, ManagerConfig{Ttl: bound.Of(8*time.Hour + 2*time.Minute), Clock: frozenClock})
        manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(8*time.Hour + 2*time.Minute), TouchInterval: bound.Of(20 * time.Minute), Clock: frozenClock, SlidingExpiry: true, AbsoluteLifetime: bound.Of(8 * time.Hour)})

        signedIn := signedInSession(t, unbounded, sessionRuntime(), "account-1")

        frozenClock.Advance(7*time.Hour + 59*time.Minute)
        held := mustSession(manager.Session(sessionRuntime(), signedIn.Id()))

        frozenClock.Advance(3*time.Minute - 200*time.Millisecond)
        wrote, touchErr := manager.TouchSession(sessionRuntime(), held)
        if nil != touchErr || true == wrote {
            t.Fatalf("expected a touch past the absolute lifetime to write nothing, got %t %v", wrote, touchErr)
        }

        frozenClock.Advance(900 * time.Millisecond)
        requireNotStored(t, storage, signedIn.Id())
    })
}

func TestManager_Session_AClampedEntryIsShortenedToWhatIsLeftOfTheLifetime(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        frozenClock := conformanceClock()
        storage := factory(t, frozenClock)
        sessionId := "0123456789abcdef0123456789abcdef"
        storeClampedEntry(t, storage, sessionId, frozenClock.Now(), frozenClock.Now().Add(-6*time.Hour))

        manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(time.Hour), Clock: frozenClock, MaxSessionTtl: bound.Of(8 * time.Hour), AbsoluteLifetime: bound.Of(8 * time.Hour)})

        frozenClock.Advance(time.Hour)
        if loaded := mustSession(manager.Session(sessionRuntime(), sessionId)); nil == loaded {
            t.Fatal("expected the clamped session served an hour before its lifetime ends")
        }

        frozenClock.Advance(time.Hour + time.Second)
        requireNotStored(t, storage, sessionId)
    })
}

func TestManager_Session_AClampedEntryEndsExactlyAtItsLastSavePlusTheMaximum(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        frozenClock := conformanceClock()
        storage := factory(t, frozenClock)
        sessionId := "0123456789abcdef0123456789abcdef"
        storeClampedEntry(t, storage, sessionId, frozenClock.Now(), frozenClock.Now())

        manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(time.Hour), Clock: frozenClock, MaxSessionTtl: bound.Of(48 * time.Hour)})

        frozenClock.Advance(48 * time.Hour)
        if ended := mustSession(manager.Session(sessionRuntime(), sessionId)); nil != ended {
            t.Fatal("expected the clamped session ended exactly at its last save plus the maximum")
        }
    })
}

func TestManager_TouchSession_NeverMovesAClampedEntryPastItsClampedEnd(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        for _, hasWrittenAt := range []bool{true, false} {
            frozenClock := conformanceClock()
            storage := factory(t, frozenClock)
            sessionId := "0123456789abcdef0123456789abcdef"
            storeClampedEntry(t, storage, sessionId, frozenClock.Now(), frozenClock.Now())
            if false == hasWrittenAt {
                values := storedEntryValues(t, storage, sessionId)
                delete(values, SessionKeyWrittenAt)
                if saveErr := storage.Save(sessionRuntime(), sessionId, values, bound.Of(720*time.Hour), sessioncontract.SaveOptions{}); nil != saveErr {
                    t.Fatalf("unexpected save error: %v", saveErr)
                }
            }

            manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(time.Hour), TouchInterval: bound.Of(20 * time.Minute), Clock: frozenClock, SlidingExpiry: true, MaxSessionTtl: bound.Of(48 * time.Hour)})

            frozenClock.Advance(40 * time.Hour)
            loaded := mustSession(manager.Session(sessionRuntime(), sessionId))
            clampEnd := frozenClock.Now().Add(48 * time.Hour)
            if true == hasWrittenAt {
                clampEnd = frozenClock.Now().Add(8 * time.Hour)
            }

            frozenClock.Advance(time.Hour)
            wrote, touchErr := manager.TouchSession(sessionRuntime(), loaded)
            if nil != touchErr || true == wrote || false == loaded.(*Session).StoredTtl().IsAbsent() {
                t.Fatalf("written at %t: expected the touch of the shortened copy to write nothing, got %t %v %v", hasWrittenAt, wrote, touchErr, loaded.(*Session).StoredTtl())
            }

            if false == hasWrittenAt {
                /* the shorten stored the maximum as the entry's ttl, so a later read is not clamped and its touch slides by the maximum */
                frozenClock.Advance(time.Hour)
                laterRead := mustSession(manager.Session(sessionRuntime(), sessionId))
                if _, clamped := laterRead.(*Session).clampEnd(); true == clamped {
                    t.Fatal("expected a later read of the shortened entry not clamped")
                }

                frozenClock.Advance(time.Minute)
                clampEnd = frozenClock.Now().Add(48 * time.Hour)
                wrote, touchErr = manager.TouchSession(sessionRuntime(), laterRead)
                if nil != touchErr || false == wrote {
                    t.Fatalf("expected the touch of a later read to write, got %t %v", wrote, touchErr)
                }

                if storedTtl, isBounded := laterRead.(*Session).StoredTtl().Value(); false == isBounded || 48*time.Hour != storedTtl {
                    t.Fatalf("expected the touch to slide by the maximum, got %v", laterRead.(*Session).StoredTtl())
                }
            }

            frozenClock.Advance(clampEnd.Sub(frozenClock.Now()) - time.Second)
            if loadResult, loadErr := storage.Load(sessionRuntime(), sessionId, sessioncontract.LoadOptions{}); nil != loadErr || false == loadResult.Found {
                t.Fatalf("written at %t: expected the entry stored up to its clamped end, got %t %v", hasWrittenAt, loadResult.Found, loadErr)
            }

            frozenClock.Advance(2 * time.Second)
            requireNotStored(t, storage, sessionId)
        }
    })
}

func TestManager_TouchSession_AClampedCutHalvesTheTouchInterval(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        frozenClock := conformanceClock()
        storage := factory(t, frozenClock)
        sessionId := "0123456789abcdef0123456789abcdef"
        storeClampedEntry(t, storage, sessionId, frozenClock.Now(), frozenClock.Now())
        values := storedEntryValues(t, storage, sessionId)
        delete(values, SessionKeyWrittenAt)
        if saveErr := storage.Save(sessionRuntime(), sessionId, values, bound.Of(47*time.Hour+20*time.Minute), sessioncontract.SaveOptions{}); nil != saveErr {
            t.Fatalf("unexpected save error: %v", saveErr)
        }

        manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(2 * time.Hour), TouchInterval: bound.Of(time.Hour), Clock: frozenClock, SlidingExpiry: true, MaxSessionTtl: bound.Of(48 * time.Hour)})

        held := mustSession(manager.Session(sessionRuntime(), sessionId))

        /* an hour left of the clamp and twenty minutes of the entry: written only under half the cut, not the manager's hour */
        frozenClock.Advance(47 * time.Hour)
        wrote, touchErr := manager.TouchSession(sessionRuntime(), held)
        if nil != touchErr || false == wrote {
            t.Fatalf("expected the touch near the clamped end to write, got %t %v", wrote, touchErr)
        }

        if storedTtl, isBounded := held.(*Session).StoredTtl().Value(); false == isBounded || time.Hour != storedTtl {
            t.Fatalf("expected the touch to store what is left of the clamp, got %v", held.(*Session).StoredTtl())
        }

        frozenClock.Advance(time.Hour - time.Second)
        if loadResult, loadErr := storage.Load(sessionRuntime(), sessionId, sessioncontract.LoadOptions{}); nil != loadErr || false == loadResult.Found {
            t.Fatalf("expected the entry stored up to its clamped end, got %t %v", loadResult.Found, loadErr)
        }

        frozenClock.Advance(2 * time.Second)
        requireNotStored(t, storage, sessionId)
    })
}

func TestManager_SaveSession_AFenceAnswerUnderADoneContextStaysUnmarked(t *testing.T) {
    for _, doorCase := range failingDoorCases() {
        if "SaveSession" != doorCase.door {
            continue
        }

        fence := exception.NewError("session was deleted and cannot be saved again", nil, ErrSessionDeleted)
        manager, storage := newDoorFailingManager(fence)

        ctx, cancel := context.WithCancel(context.Background())
        defer cancel()
        storage.cancel = cancel

        doorErr := doorCase.call(t, manager, storage, sessionRuntimeUnder(ctx))
        if false == exception.ChainIs(doorErr, ErrSessionDeleted) || true == exception.IsInfrastructureFailure(doorErr) {
            t.Fatalf("expected the fence answer handed on unmarked, got %v", doorErr)
        }
    }
}

func TestManager_TouchSession_ACopyHeldPastItsClampedEndWritesNothingWhenTheShortenFailed(t *testing.T) {
    frozenClock := conformanceClock()
    storage := &doorFailingStorage{Storage: NewInMemoryStorage(InMemoryStorageConfig{Clock: frozenClock}), failingDoor: "Shorten", failure: exception.MarkInfrastructureFailure(errors.New("the store did not answer"))}
    sessionId := "0123456789abcdef0123456789abcdef"
    storeClampedEntry(t, storage, sessionId, frozenClock.Now(), frozenClock.Now())
    values := storedEntryValues(t, storage, sessionId)
    if saveErr := storage.Storage.Save(sessionRuntime(), sessionId, values, bound.Of(48*time.Hour+200*time.Millisecond), sessioncontract.SaveOptions{}); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(time.Hour), TouchInterval: bound.Of(20 * time.Minute), Clock: frozenClock, SlidingExpiry: true, MaxSessionTtl: bound.Of(48 * time.Hour)})

    frozenClock.Advance(40 * time.Hour)
    held := mustSession(manager.Session(sessionRuntime(), sessionId))

    frozenClock.Advance(8 * time.Hour)
    wrote, touchErr := manager.TouchSession(sessionRuntime(), held)
    if nil != touchErr || true == wrote {
        t.Fatalf("expected a touch at the clamped end to write nothing, got %t %v", wrote, touchErr)
    }
}

func newCappedManager(t *testing.T) *Manager {
    t.Helper()

    return NewManager(NewInMemoryStorage(InMemoryStorageConfig{MaxSessions: bound.Of(1)}), ManagerConfig{OwnsStorage: true})
}

func savedCappedSession(t *testing.T, manager *Manager) sessioncontract.Session {
    t.Helper()

    sessionInstance := mustSession(manager.NewSession(sessionRuntime()))
    sessionInstance.Set("user", "signed-in")
    if saveErr := manager.SaveSession(sessionRuntime(), sessionInstance); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    return sessionInstance
}

func requireVisitorRefusedAsFull(t *testing.T, manager *Manager, expectedRefused bool) {
    t.Helper()

    visitor := mustSession(manager.NewSession(sessionRuntime()))
    visitor.Set("visit", true)
    saveErr := manager.SaveSession(sessionRuntime(), visitor)
    if expectedRefused != errors.Is(saveErr, ErrStorageFull) || (false == expectedRefused && nil != saveErr) {
        t.Fatalf("expected a visitor refused as full %t, got %v", expectedRefused, saveErr)
    }
}

func TestManager_RegenerateSession_KeepsThePlaceOfTheRotatedSessionFromAVisitor(t *testing.T) {
    manager := newCappedManager(t)
    stored := savedCappedSession(t, manager)

    rotated := mustSession(manager.RegenerateSession(sessionRuntime(), stored))
    if false == HoldsReservedPlace(rotated) {
        t.Fatalf("expected the rotated session to hold the place reserved for it")
    }

    requireVisitorRefusedAsFull(t, manager, true)

    if saveErr := manager.SaveSession(sessionRuntime(), rotated); nil != saveErr {
        t.Fatalf("expected the rotated session saved in the place reserved for it, got %v", saveErr)
    }

    if true == HoldsReservedPlace(rotated) {
        t.Fatalf("expected a saved session to hold no reserved place")
    }
}

func TestManager_RegenerateSession_ASessionRotatedTwiceIsNeverRefusedAsFull(t *testing.T) {
    manager := newCappedManager(t)
    stored := savedCappedSession(t, manager)

    firstRotation := mustSession(manager.RegenerateSession(sessionRuntime(), stored))
    secondRotation := mustSession(manager.RegenerateSession(sessionRuntime(), firstRotation))

    requireVisitorRefusedAsFull(t, manager, true)

    if saveErr := manager.SaveSession(sessionRuntime(), secondRotation); nil != saveErr {
        t.Fatalf("expected the session rotated twice saved, got %v", saveErr)
    }

    if loadResult, _ := manager.storage.Load(sessionRuntime(), secondRotation.Id(), sessioncontract.LoadOptions{}); false == loadResult.Found {
        t.Fatalf("expected the session rotated twice held")
    }

    requireVisitorRefusedAsFull(t, manager, true)
}

func TestManager_SaveSession_AClearedRotationFreesThePlaceReservedForIt(t *testing.T) {
    manager := newCappedManager(t)
    stored := savedCappedSession(t, manager)

    rotated := mustSession(manager.RegenerateSession(sessionRuntime(), stored))
    rotated.Clear()
    if saveErr := manager.SaveSession(sessionRuntime(), rotated); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    requireVisitorRefusedAsFull(t, manager, false)
}

func TestManager_DeleteSession_OfARotationNeverSavedFreesThePlaceReservedForIt(t *testing.T) {
    manager := newCappedManager(t)
    stored := savedCappedSession(t, manager)

    rotated := mustSession(manager.RegenerateSession(sessionRuntime(), stored))
    if deleteErr := manager.DeleteSession(sessionRuntime(), rotated.Id()); nil != deleteErr {
        t.Fatalf("unexpected delete error: %v", deleteErr)
    }

    requireVisitorRefusedAsFull(t, manager, false)
}

func TestManager_RegenerateSession_OfASessionNeverStoredReservesNoPlace(t *testing.T) {
    manager := newCappedManager(t)

    minted := mustSession(manager.NewSession(sessionRuntime()))
    rotated := mustSession(manager.RegenerateSession(sessionRuntime(), minted))

    if true == HoldsReservedPlace(rotated) || true == HoldsReservedPlace(minted) {
        t.Fatalf("expected no reserved place for a session never stored")
    }

    if true == HoldsReservedPlace(&foreignSession{}) {
        t.Fatalf("expected a foreign session to hold no reserved place")
    }

    requireVisitorRefusedAsFull(t, manager, false)
}

type saveFailingStorage struct {
    *InMemoryStorage
    failSave bool
}

func (instance *saveFailingStorage) Save(runtimeInstance containercontract.Runtime, sessionId string, data map[string]any, ttl bound.Duration, options sessioncontract.SaveOptions) error {
    if true == instance.failSave {
        return errors.New("save refused")
    }

    return instance.InMemoryStorage.Save(runtimeInstance, sessionId, data, ttl, options)
}

func TestManager_SaveSession_AFailedSaveOfARotationKeepsThePlaceToFree(t *testing.T) {
    storage := &saveFailingStorage{InMemoryStorage: NewInMemoryStorage(InMemoryStorageConfig{MaxSessions: bound.Of(1)})}
    manager := NewManager(storage, ManagerConfig{OwnsStorage: true})
    stored := savedCappedSession(t, manager)

    rotated := mustSession(manager.RegenerateSession(sessionRuntime(), stored))
    storage.failSave = true
    if saveErr := manager.SaveSession(sessionRuntime(), rotated); nil == saveErr {
        t.Fatalf("expected the save refused")
    }
    storage.failSave = false

    if false == HoldsReservedPlace(rotated) {
        t.Fatalf("expected the rotated session to still hold the place reserved for it after a failed save")
    }

    if deleteErr := manager.DeleteSession(sessionRuntime(), rotated.Id()); nil != deleteErr {
        t.Fatalf("unexpected delete error: %v", deleteErr)
    }

    requireVisitorRefusedAsFull(t, manager, false)
}

func TestManager_TouchAndAdmitSession_RefuseANilAndAnUnavailableSession(t *testing.T) {
    storage := &storageCallCountingStorage{}
    manager := NewManager(storage, ManagerConfig{SlidingExpiry: true})
    unavailable := NewUnavailableSession(exception.MarkInfrastructureFailure(errors.New("session store is down")))

    _, touchNilErr := manager.TouchSession(sessionRuntime(), nil)
    requireErrorMessage(t, touchNilErr, "session is nil in touch session")

    var typedNil *Session
    requireErrorMessage(t, manager.AdmitSession(sessionRuntime(), typedNil, "u-1"), "session is nil in admit session")

    if wrote, touchErr := manager.TouchSession(sessionRuntime(), unavailable); true == wrote || nil != touchErr {
        t.Fatalf("expected an unavailable session left untouched without an error, got %v %v", wrote, touchErr)
    }

    admitErr := manager.AdmitSession(sessionRuntime(), unavailable, "u-1")
    requireErrorMessage(t, admitErr, "the session is unavailable, its storage could not answer")

    if false == exception.IsInfrastructureFailure(admitErr) || "AdmitSession" != exception.FromError(admitErr).Context()["door"] {
        t.Fatalf("expected the unavailable admission marked as an outage and refused at its own door, got %v", admitErr)
    }

    if 0 != storage.loadCalls+storage.saveCalls+storage.deleteCalls {
        t.Fatalf("expected no storage call, got %d loads, %d saves and %d deletes", storage.loadCalls, storage.saveCalls, storage.deleteCalls)
    }
}

func TestManager_AdmitSession_OfASessionTheManagerDidNotBuildSavesAndAdmitsIt(t *testing.T) {
    frozenClock := conformanceClock()
    manager := NewManager(NewInMemoryStorage(InMemoryStorageConfig{Clock: frozenClock}), ManagerConfig{Clock: frozenClock, MaxSessionsPerAccount: bound.Of(1)})

    older := &foreignSession{id: generateSessionId(), values: map[string]any{"k": "older"}, modified: true}
    if admitErr := manager.AdmitSession(sessionRuntime(), older, "u-1"); nil != admitErr {
        t.Fatalf("unexpected admit error: %v", admitErr)
    }

    if nil == mustSession(manager.Session(sessionRuntime(), older.Id())) {
        t.Fatal("expected the foreign session saved by its admission")
    }

    newer := &foreignSession{id: generateSessionId(), values: map[string]any{"k": "newer"}, modified: true}
    if admitErr := manager.AdmitSession(sessionRuntime(), newer, "u-1"); nil != admitErr {
        t.Fatalf("unexpected admit error: %v", admitErr)
    }

    if nil != mustSession(manager.Session(sessionRuntime(), older.Id())) {
        t.Fatal("expected the older foreign session ended past the cap, so its admission indexed it")
    }

    if nil == mustSession(manager.Session(sessionRuntime(), newer.Id())) {
        t.Fatal("expected the newer foreign session kept")
    }
}

func TestManager_AdmitSession_OfAClearedSessionIsRefusedAsDeleted(t *testing.T) {
    manager := NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{})

    signedIn := signIn(t, manager, "u-1")
    loaded := mustSession(manager.Session(sessionRuntime(), signedIn.Id()))
    loaded.Clear()

    if admitErr := manager.AdmitSession(sessionRuntime(), loaded, "u-1"); false == errors.Is(admitErr, ErrSessionDeleted) {
        t.Fatalf("expected the admission of a cleared session refused as deleted, got %v", admitErr)
    }
}

func TestManager_TouchSession_ARecoveredAdmissionOfAnEntryThatLapsedSinceTheLoadAnswersNoTouchAndNoError(t *testing.T) {
    frozenClock := conformanceClock()
    storage := NewInMemoryStorage(InMemoryStorageConfig{Clock: frozenClock})
    manager := NewManager(storage, ManagerConfig{Ttl: bound.Of(24 * time.Hour), Clock: frozenClock, MaxSessionsPerAccount: bound.Of(1)})

    pendingId := "0123456789abcdef0123456789abcdef"
    seedPendingEntry(t, storage, pendingId, "account-1", nil)

    loaded := mustSession(manager.Session(sessionRuntime(), pendingId))
    frozenClock.Advance(25 * time.Hour)

    touched, touchErr := manager.TouchSession(sessionRuntime(), loaded)
    if true == touched || nil != touchErr {
        t.Fatalf("expected an entry gone since the load to answer no touch and no error, got %v and %v", touched, touchErr)
    }
}

func newLoweredTtlManagers(storage sessioncontract.Storage, frozenClock *clock.FrozenClock) (*Manager, *Manager) {
    longer := NewManager(storage, ManagerConfig{Ttl: bound.Of(24 * time.Hour), Clock: frozenClock, SlidingExpiry: true})
    lowered := NewManager(storage, ManagerConfig{Ttl: bound.Of(12 * time.Hour), Clock: frozenClock, SlidingExpiry: true})

    return longer, lowered
}

func TestManager_Session_ALoweredTtlClampsAnEntryStoredUnderTheLongerOneAtLoad(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        frozenClock := conformanceClock()
        storage := factory(t, frozenClock)
        longer, lowered := newLoweredTtlManagers(storage, frozenClock)

        pastTheLoweredTtl := savedSession(t, longer, sessionRuntime())
        frozenClock.Advance(2 * time.Hour)
        withinTheLoweredTtl := savedSession(t, longer, sessionRuntime())

        frozenClock.Advance(11 * time.Hour)

        if gone, loadErr := lowered.Session(sessionRuntime(), pastTheLoweredTtl.Id()); nil != gone || nil != loadErr {
            t.Fatalf("expected an entry saved 13h ago ended under a 12h ttl, got %v, %v", gone, loadErr)
        }

        requireNotStored(t, storage, pastTheLoweredTtl.Id())

        loaded := mustSession(lowered.Session(sessionRuntime(), withinTheLoweredTtl.Id()))
        if nil == loaded || false == loaded.(*Session).Ttl().IsAbsent() {
            t.Fatalf("expected the entry within the lowered ttl answered on the manager's ttl, got %v", loaded)
        }

        if stored := storedEntryValues(t, storage, withinTheLoweredTtl.Id()); "12h0m0s" != stored[SessionKeyStoredTtl] || true == hasKey(stored, SessionKeyTtl) {
            t.Fatalf("expected the shorten to record the lowered ttl and give the entry no ttl of its own, got %v", stored)
        }

        frozenClock.Advance(time.Hour + time.Second)

        requireNotStored(t, storage, withinTheLoweredTtl.Id())
    })
}

func hasKey(values map[string]any, key string) bool {
    _, has := values[key]

    return has
}

func TestManager_TouchSession_ASlidingSessionTouchedSinceItsSaveIsNotEndedByALoweredMaximum(t *testing.T) {
    runEveryStorage(t, func(t *testing.T, factory storageFactory) {
        frozenClock := conformanceClock()
        storage := factory(t, frozenClock)
        remembering := NewManager(storage, ManagerConfig{Ttl: bound.Of(time.Hour), Clock: frozenClock, SlidingExpiry: true, MaxSessionTtl: bound.Of(720 * time.Hour)})
        lowered := NewManager(storage, ManagerConfig{Ttl: bound.Of(time.Hour), Clock: frozenClock, SlidingExpiry: true, MaxSessionTtl: bound.Of(48 * time.Hour)})

        remembered := rememberedSession(t, remembering, 720*time.Hour)

        frozenClock.Advance(71 * time.Hour)
        held := mustSession(remembering.Session(sessionRuntime(), remembered.Id()))
        if wrote, touchErr := remembering.TouchSession(sessionRuntime(), held); nil != touchErr || false == wrote {
            t.Fatalf("expected the touch to write, got %t (%v)", wrote, touchErr)
        }

        if stored := storedEntryValues(t, storage, remembered.Id()); formatSessionInstant(frozenClock.Now()) != stored[SessionKeyWrittenAt] || "720h0m0s" != stored[SessionKeyStoredTtl] {
            t.Fatalf("expected the touch to record its instant and its ttl, got %v", stored)
        }

        frozenClock.Advance(time.Hour)
        if alive := mustSession(lowered.Session(sessionRuntime(), remembered.Id())); nil == alive {
            t.Fatal("expected a session touched an hour ago alive under the lowered maximum")
        }

        frozenClock.Advance(47*time.Hour - time.Second)
        if alive := mustSession(lowered.Session(sessionRuntime(), remembered.Id())); nil == alive {
            t.Fatal("expected the session alive a second before 48h after its last touch")
        }

        frozenClock.Advance(time.Second)
        if gone, _ := lowered.Session(sessionRuntime(), remembered.Id()); nil != gone {
            t.Fatal("expected the entry gone 48h after its last touch")
        }
    })
}

func TestManager_ASessionHeldPastTheRetentionIsNotBroughtBackOnceItsEntryIsGone(t *testing.T) {
    frozenClock := conformanceClock()
    manager := NewManager(NewInMemoryStorage(InMemoryStorageConfig{Clock: frozenClock}), ManagerConfig{Ttl: bound.Of(24 * time.Hour), Clock: frozenClock, TombstoneRetention: bound.Of(time.Minute)})

    save := func(sessionInstance sessioncontract.Session) error {
        sessionInstance.Set("seen", frozenClock.Now().String())

        return manager.SaveSession(sessionRuntime(), sessionInstance)
    }

    minted := mustSession(manager.NewSession(sessionRuntime()))
    if saveErr := save(minted); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }
    held := mustSession(manager.Session(sessionRuntime(), minted.Id()))

    frozenClock.Advance(2 * time.Minute)
    if saveErr := save(held); nil != saveErr {
        t.Fatalf("expected a stored session saved however long it is held, got %v", saveErr)
    }

    if deleteErr := manager.DeleteSession(sessionRuntime(), minted.Id()); nil != deleteErr {
        t.Fatalf("unexpected delete error: %v", deleteErr)
    }
    frozenClock.Advance(2 * time.Minute)

    for name, holder := range map[string]sessioncontract.Session{"loaded": held, "minted": minted} {
        if saveErr := save(holder); false == errors.Is(saveErr, ErrSessionDeleted) {
            t.Fatalf("%s: expected the save refused past the retention, got %v", name, saveErr)
        }

        if _, rotateErr := manager.RegenerateSession(sessionRuntime(), holder); false == errors.Is(rotateErr, ErrSessionDeleted) {
            t.Fatalf("%s: expected the rotation refused past the retention, got %v", name, rotateErr)
        }
    }

    if stored := mustSession(manager.Session(sessionRuntime(), minted.Id())); nil != stored {
        t.Fatalf("expected the ended session to stay gone")
    }
}

func TestManager_ARotationOfASessionHeldPastTheRetentionStillNamesTheRotationThatEndedIt(t *testing.T) {
    frozenClock := conformanceClock()
    manager := NewManager(NewInMemoryStorage(InMemoryStorageConfig{Clock: frozenClock}), ManagerConfig{Clock: frozenClock, TombstoneRetention: bound.Of(time.Minute)})

    minted := mustSession(manager.NewSession(sessionRuntime()))
    minted.Set("key", "value")
    if saveErr := manager.SaveSession(sessionRuntime(), minted); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }
    held := mustSession(manager.Session(sessionRuntime(), minted.Id()))
    rotating := mustSession(manager.Session(sessionRuntime(), minted.Id()))

    frozenClock.Advance(2 * time.Minute)
    if _, rotateErr := manager.RegenerateSession(sessionRuntime(), rotating); nil != rotateErr {
        t.Fatalf("unexpected rotation error: %v", rotateErr)
    }

    if _, rotateErr := manager.RegenerateSession(sessionRuntime(), held); false == errors.Is(rotateErr, ErrSessionRotated) || false == errors.Is(rotateErr, ErrSessionDeleted) {
        t.Fatalf("expected the refusal to name the rotation, got %v", rotateErr)
    }
}

func TestManager_AClockSteppedBackDoesNotBringASignedOutSessionBack(t *testing.T) {
    frozenClock := conformanceClock()
    manager := NewManager(NewInMemoryStorage(InMemoryStorageConfig{Clock: frozenClock}), ManagerConfig{Clock: frozenClock, TombstoneRetention: bound.Of(time.Minute)})

    held := mustSession(manager.NewSession(sessionRuntime()))
    held.Set("key", "value")
    if saveErr := manager.SaveSession(sessionRuntime(), held); nil != saveErr {
        t.Fatalf("unexpected save error: %v", saveErr)
    }

    frozenClock.TravelTo(frozenClock.Now().Add(-time.Hour))
    if deleteErr := manager.DeleteSession(sessionRuntime(), held.Id()); nil != deleteErr {
        t.Fatalf("unexpected delete error: %v", deleteErr)
    }
    frozenClock.Advance(2 * time.Minute)

    held.Set("key", "later")
    if saveErr := manager.SaveSession(sessionRuntime(), held); false == errors.Is(saveErr, ErrSessionDeleted) {
        t.Fatalf("expected the save refused, got %v", saveErr)
    }
}
