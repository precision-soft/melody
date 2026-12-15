package security

import (
    "context"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    melodyhttp "github.com/precision-soft/melody/v4/http"
    melodysecuritycontract "github.com/precision-soft/melody/v4/security/contract"
    melodysession "github.com/precision-soft/melody/v4/session"
    melodysessioncontract "github.com/precision-soft/melody/v4/session/contract"
)

func TestSessionLogoutHandlerLeavesEndingTheSessionToTheDoor(t *testing.T) {
    storage := melodysession.NewInMemoryStorage(melodysession.InMemoryStorageConfig{})
    defer storage.CloseWithContext(context.Background())

    manager := melodysession.NewManager(storage, melodysession.ManagerConfig{Ttl: bound.Of(time.Hour)})

    sessionInstance := mustSession(manager.NewSession(exampleTestRuntime()))
    sessionInstance.Set(SessionKeySecurityUserId, "user-1")
    sessionInstance.Set(SessionKeySecurityRoles, []string{"ROLE_USER"})

    if err := manager.SaveSession(exampleTestRuntime(), sessionInstance); nil != err {
        t.Fatalf("the session was not saved: %v", err)
    }

    sessionId := sessionInstance.Id()

    request := plainRequest(t)
    _ = melodyhttp.SetRequestSession(request, sessionInstance)

    result, err := NewSessionLogoutHandler().Logout(nil, request, melodysecuritycontract.LogoutInput{})
    if nil != err {
        t.Fatalf("the logout door failed: %v", err)
    }

    if nil == result || nil != result.Response {
        t.Fatalf("expected no response of its own, so the door answers, got %+v", result)
    }

    if false != sessionInstance.IsCleared() {
        t.Fatal("expected the session left for the door to end")
    }

    if loadResult, _ := storage.Load(exampleTestRuntime(), sessionId, melodysessioncontract.LoadOptions{}); false == loadResult.Found {
        t.Fatal("expected the entry left for the door's response path")
    }
}

func TestSessionLogoutHandlerAnswersTheErrorOfARequestCarryingNoSession(t *testing.T) {
    result, err := NewSessionLogoutHandler().Logout(nil, plainRequest(t), melodysecuritycontract.LogoutInput{})
    if nil == err || nil != result {
        t.Fatalf("expected the read's error and no result, got %+v and %v", result, err)
    }
}

