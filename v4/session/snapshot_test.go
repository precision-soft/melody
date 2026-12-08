package session

import (
    "testing"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/exception"
    sessioncontract "github.com/precision-soft/melody/v4/session/contract"
)

type divergentSnapshotSession struct {
    foreignSession
}

func (instance *divergentSnapshotSession) Snapshot() (map[string]any, bool, bool) {
    return map[string]any{"door": "snapshot"}, true, true
}

func TestSnapshot_AnswersTheSessionsOwnSnapshot(t *testing.T) {
    sessionInstance := &divergentSnapshotSession{
        foreignSession: foreignSession{id: "divergent", values: map[string]any{"door": "accessors"}},
    }

    values, modified, cleared := Snapshot(sessionInstance)

    if "snapshot" != values["door"] || false == modified || false == cleared {
        t.Fatalf("expected the session's own snapshot, got %v %t %t", values, modified, cleared)
    }
}

func TestSnapshot_ReadsTheFrameworkSession(t *testing.T) {
    manager := NewManager(NewInMemoryStorage(InMemoryStorageConfig{}), ManagerConfig{Ttl: bound.UnlimitedDuration()})

    sessionInstance := mustSession(manager.NewSession(sessionRuntime()))
    sessionInstance.Set("key", "value")

    values, modified, cleared := Snapshot(sessionInstance)
    if "value" != values["key"] || false == modified || true == cleared {
        t.Fatalf("expected the framework session's own reading, got %v %t %t", values, modified, cleared)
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
