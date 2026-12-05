//go:build unix

package atomicfile

import (
    "os"
    "path/filepath"
    "syscall"
    "testing"
)

func TestWrite_ANewDestinationIsCreatedUnderTheProcessUmask(t *testing.T) {
    previousUmask := syscall.Umask(0o077)
    t.Cleanup(func() { syscall.Umask(previousUmask) })

    destination := filepath.Join(t.TempDir(), "new.txt")
    if writeErr := Write(destination, []byte("payload"), WriteConfig{}); nil != writeErr {
        t.Fatalf("unexpected write error: %v", writeErr)
    }

    info, statErr := os.Stat(destination)
    if nil != statErr {
        t.Fatalf("stat: %v", statErr)
    }

    if os.FileMode(0o600) != info.Mode().Perm() {
        t.Fatalf("expected the default 0640 narrowed to 0600 by the umask 077, got %#o", info.Mode().Perm())
    }
}

func TestWrite_AnExistingDestinationKeepsItsModeUnderANarrowerUmask(t *testing.T) {
    destination := filepath.Join(t.TempDir(), "existing.txt")
    if writeErr := os.WriteFile(destination, []byte("before"), 0o644); nil != writeErr {
        t.Fatalf("seed: %v", writeErr)
    }
    if chmodErr := os.Chmod(destination, 0o644); nil != chmodErr {
        t.Fatalf("chmod: %v", chmodErr)
    }

    previousUmask := syscall.Umask(0o077)
    t.Cleanup(func() { syscall.Umask(previousUmask) })

    if writeErr := Write(destination, []byte("after"), WriteConfig{}); nil != writeErr {
        t.Fatalf("unexpected write error: %v", writeErr)
    }

    info, _ := os.Stat(destination)
    if os.FileMode(0o644) != info.Mode().Perm() {
        t.Fatalf("expected the existing 0644 kept, got %#o", info.Mode().Perm())
    }
}
