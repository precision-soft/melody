package config

import (
    "path/filepath"
    "testing"
)

func TestAnchorPath_JoinsARelativePathToTheProjectDirectoryAndLeavesAnAbsoluteOne(t *testing.T) {
    if filepath.Join("/project", "var", "sessions") != AnchorPath(filepath.Join("var", "sessions"), "/project") {
        t.Fatalf("expected the relative path joined to the project directory, got %s", AnchorPath(filepath.Join("var", "sessions"), "/project"))
    }

    if "/absolute/sessions" != AnchorPath("/absolute/sessions", "/project") {
        t.Fatalf("expected the absolute path untouched, got %s", AnchorPath("/absolute/sessions", "/project"))
    }

    if "" != AnchorPath("", "/project") {
        t.Fatalf("expected the empty path to stay empty, got %s", AnchorPath("", "/project"))
    }
}

func TestAnchorPath_WithoutAProjectDirectoryKeepsTheRelativePath(t *testing.T) {
    if filepath.Join("var", "sessions") != AnchorPath(filepath.Join("var", "sessions"), "") {
        t.Fatalf("expected the relative path kept, got %s", AnchorPath(filepath.Join("var", "sessions"), ""))
    }
}
