package http

import "testing"

func TestJoinPaths(t *testing.T) {
    if "/api/user" != joinPaths("/api", "/user") {
        t.Fatalf("unexpected join result")
    }

    if "/api/user" != joinPaths("/api/", "user") {
        t.Fatalf("unexpected join result")
    }

    if "/api/user" != joinPaths("api", "user") {
        t.Fatalf("unexpected join result")
    }

    if "" != joinPaths("", "") {
        t.Fatalf("unexpected join result")
    }

    if "/api" != joinPaths("/api", "") {
        t.Fatalf("unexpected join result")
    }

    if "/user" != joinPaths("", "/user") {
        t.Fatalf("unexpected join result")
    }
}
