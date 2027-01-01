package internal

import (
    "testing"
)

func TestDoorPathIsLiteral_AnswersOnlyForAPathServedAsWritten(t *testing.T) {
    for path, expected := range map[string]bool{
        "/":              true,
        "/login":         true,
        "/account/csrf/": true,
        "login":          false,
        "/login/../x":    false,
        "/a//b":          false,
        "//":             false,
        "/login//":       false,
        "/login?next=1":  false,
        "/login#top":     false,
        "/%6Cogin":       false,
        "/a\\b":          false,
        "/log in":        false,
        "/users/:id":     false,
        "/files/*rest":   false,
        "/users/{id}":    false,
    } {
        if expected != DoorPathIsLiteral(path) {
            t.Fatalf("expected %q answered %v", path, expected)
        }
    }
}
