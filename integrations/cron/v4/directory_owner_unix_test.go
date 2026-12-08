//go:build unix

package cron

import (
    "errors"
    "os"
    "path/filepath"
    "strconv"
    "testing"
)

func TestDirectoryOwner_AnswersTheIdsOwningADirectory(t *testing.T) {
    information, statErr := os.Stat(t.TempDir())
    if nil != statErr {
        t.Fatalf("stat: %v", statErr)
    }

    userId, groupId, reported := directoryOwner(information)
    if false == reported || strconv.Itoa(os.Getuid()) != userId || strconv.Itoa(os.Getgid()) != groupId {
        t.Fatalf("expected %d:%d reported, got %q:%q %v", os.Getuid(), os.Getgid(), userId, groupId, reported)
    }
}

func TestMakeDirectoriesBelow_CreatesTheMissingComponentsAndHandsOnlyThose(t *testing.T) {
    root := t.TempDir()

    if mkdirErr := os.Mkdir(filepath.Join(root, "a"), 0o755); nil != mkdirErr {
        t.Fatalf("setup: %v", mkdirErr)
    }

    handed := make([]string, 0)
    makeErr := makeDirectoriesBelow(root, filepath.Join(root, "a", "b", "c"), 0o750, func(directory string, descriptor int) error {
        handed = append(handed, directory)

        return nil
    }, func(directory string, descriptor int) error { return nil })
    if nil != makeErr {
        t.Fatalf("make: %v", makeErr)
    }

    expected := []string{filepath.Join(root, "a", "b"), filepath.Join(root, "a", "b", "c")}
    if len(expected) != len(handed) || expected[0] != handed[0] || expected[1] != handed[1] {
        t.Fatalf("expected only the created components handed, got %v", handed)
    }

    information, statErr := os.Stat(filepath.Join(root, "a", "b", "c"))
    if nil != statErr || false == information.IsDir() {
        t.Fatalf("expected the leaf created, got %v", statErr)
    }
}

func TestMakeDirectoriesBelow_TheRootItselfIsNothingToMake(t *testing.T) {
    root := t.TempDir()

    makeErr := makeDirectoriesBelow(root, root, 0o750, func(directory string, descriptor int) error {
        t.Fatalf("expected nothing handed, got %s", directory)

        return nil
    }, func(directory string, descriptor int) error {
        t.Fatalf("expected nothing judged, got %s", directory)

        return nil
    })
    if nil != makeErr {
        t.Fatalf("make: %v", makeErr)
    }
}

func TestMakeDirectoriesBelow_ARegularFileInThePathIsRefusedAsReplaced(t *testing.T) {
    root := t.TempDir()

    if writeErr := os.WriteFile(filepath.Join(root, "a"), []byte("x"), 0o644); nil != writeErr {
        t.Fatalf("setup: %v", writeErr)
    }

    makeErr := makeDirectoriesBelow(root, filepath.Join(root, "a", "b"), 0o750, func(directory string, descriptor int) error { return nil }, func(directory string, descriptor int) error { return nil })
    if false == errors.Is(makeErr, ErrLogDirectoryReplaced) {
        t.Fatalf("expected ErrLogDirectoryReplaced, got %v", makeErr)
    }
}

func TestMakeDirectoriesBelow_AHandOverFailureStopsTheWalk(t *testing.T) {
    root := t.TempDir()
    refused := errors.New("refused")

    makeErr := makeDirectoriesBelow(root, filepath.Join(root, "a", "b"), 0o750, func(directory string, descriptor int) error { return refused }, func(directory string, descriptor int) error { return nil })
    if false == errors.Is(makeErr, refused) {
        t.Fatalf("expected the hand-over failure answered, got %v", makeErr)
    }

    if _, statErr := os.Stat(filepath.Join(root, "a", "b")); false == errors.Is(statErr, os.ErrNotExist) {
        t.Fatalf("expected the walk stopped at the refused component, got %v", statErr)
    }
}
