package user

import (
    "fmt"
    nethttp "net/http"
    "strings"
    "testing"

    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/event"
    examplesecurity "github.com/precision-soft/melody/v4/.example/security"
    "github.com/precision-soft/melody/v4/.example/service"
)

func TestApiDeleteHandlerRefusesAPeerAdministratorAndRemovesNothing(t *testing.T) {
    userRepository := newRecordingUserRepository(administrator("admin-1"), administrator("admin-2"))
    runtimeInstance := adminRuntime(t, userRepository, "admin-1", []string{entity.RoleAdmin})

    statusCode, body := callDoor(t, runtimeInstance, ApiDeleteHandler(), nethttp.MethodDelete, "/users/api/delete/admin-2/", map[string]string{"id": "admin-2"}, "")
    if nethttp.StatusForbidden != statusCode {
        t.Fatalf("a delete of a peer administrator answered %d: %s", statusCode, body)
    }

    userRepository.stored(t, "admin-2")

    statusCode, body = callDoor(t, runtimeInstance, ApiDeleteHandler(), nethttp.MethodDelete, "/users/api/delete/admin-1/", map[string]string{"id": "admin-1"}, "")
    if nethttp.StatusOK != statusCode {
        t.Fatalf("an administrator's delete of their own account answered %d: %s", statusCode, body)
    }
}

func TestApiDeleteHandlerDecidesThePeerRefusalOnTheDirectoryNotTheCache(t *testing.T) {
    userRepository := newRecordingUserRepository(administrator("admin-1"), administrator("admin-2"))
    cacheInstance := &valueCache{values: map[string]any{service.CacheKeyUserById("admin-2"): editor("admin-2")}}
    runtimeInstance := adminRuntimeOverCache(t, userRepository, cacheInstance, "admin-1", []string{entity.RoleAdmin})

    statusCode, body := callDoor(t, runtimeInstance, ApiDeleteHandler(), nethttp.MethodDelete, "/users/api/delete/admin-2/", map[string]string{"id": "admin-2"}, "")
    if nethttp.StatusForbidden != statusCode {
        t.Fatalf("a promoted peer the cache still holds as an editor answered %d: %s", statusCode, body)
    }

    userRepository.stored(t, "admin-2")
}

func TestApiDeleteHandlerAnswersASavedDeletionWhoseTokensWereNotRevoked(t *testing.T) {
    userRepository := newRecordingUserRepository(administrator("admin-1"), editor("editor-1"))
    dispatcher := &failingEventDispatcher{eventName: event.EventUserDeleted, err: fmt.Errorf("%w: redis is down", examplesecurity.ErrAccessTokensNotRevoked)}
    runtimeInstance := adminRuntimeOverDispatcher(t, userRepository, &valueCache{values: map[string]any{}}, dispatcher, "admin-1", []string{entity.RoleAdmin})

    statusCode, body := callDoor(t, runtimeInstance, ApiDeleteHandler(), nethttp.MethodDelete, "/users/api/delete/editor-1/", map[string]string{"id": "editor-1"}, "")
    if nethttp.StatusInternalServerError != statusCode || false == strings.Contains(body, examplesecurity.AccessTokensNotRevokedMessage) {
        t.Fatalf("expected 500 naming the saved deletion and the tokens not revoked, got %d: %s", statusCode, body)
    }

    if _, exists, _ := userRepository.FindById(exampleTestRuntime(), "editor-1"); true == exists {
        t.Fatalf("expected the deletion saved")
    }
}
