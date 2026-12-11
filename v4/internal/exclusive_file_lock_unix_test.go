//go:build unix

package internal

import (
    "errors"
    "path/filepath"
    "testing"
)

func TestTryExclusiveFileLock_ASecondHolderIsRefusedUntilTheFirstCloses(t *testing.T) {
    path := filepath.Join(t.TempDir(), "resource.lock")

    first, firstErr := TryExclusiveFileLock(path, 0o600)
    if nil != firstErr {
        t.Fatalf("unexpected lock error: %v", firstErr)
    }

    if _, secondErr := TryExclusiveFileLock(path, 0o600); false == errors.Is(secondErr, ErrExclusiveFileLockBusy) {
        t.Fatalf("expected a second holder refused as busy, got %v", secondErr)
    }

    _ = first.Close()

    again, againErr := TryExclusiveFileLock(path, 0o600)
    if nil != againErr {
        t.Fatalf("expected the lock free once the first holder closed, got %v", againErr)
    }

    _ = again.Close()
}

func TestTryExclusiveFileLock_AnswersTheOpenFailure(t *testing.T) {
    if _, lockErr := TryExclusiveFileLock(filepath.Join(t.TempDir(), "missing", "resource.lock"), 0o600); nil == lockErr || true == errors.Is(lockErr, ErrExclusiveFileLockBusy) {
        t.Fatalf("expected the open failure answered, got %v", lockErr)
    }
}
