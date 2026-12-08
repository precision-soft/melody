//go:build unix

package storage

import (
    "bufio"
    "errors"
    "io"
    "os"
    "os/exec"
    "path/filepath"
    "strings"
    "sync"
    "syscall"
    "testing"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/internal"
    storagecontract "github.com/precision-soft/melody/v4/storage/contract"
)

func TestLocalStorage_GetRefusesANamedPipe(t *testing.T) {
    base := t.TempDir()
    local := NewLocalStorage(base, LocalStorageConfig{})
    runtimeInstance := testRuntime()

    if mkfifoErr := syscall.Mkfifo(filepath.Join(base, "pipe"), 0o600); nil != mkfifoErr {
        t.Skipf("mkfifo is not available here: %v", mkfifoErr)
    }

    answered := make(chan error, 1)
    go func() {
        object, getErr := local.Get(runtimeInstance, "pipe", storagecontract.GetOptions{})
        if nil != object.Body {
            _ = object.Body.Close()
            getErr = errors.New("a body beside the refusal")
        }
        answered <- getErr
    }()

    select {
    case getErr := <-answered:
        if nil == getErr || false == strings.Contains(getErr.Error(), "not a regular object") {
            t.Fatalf("expected the pipe refused, got %v", getErr)
        }
    case <-time.After(2 * time.Second):
        t.Fatal("expected Get to answer at once on a named pipe")
    }

    if exists, existsErr := Exists(For(runtimeInstance, local), "pipe"); nil == existsErr || false == strings.Contains(existsErr.Error(), "not a regular object") || true == exists {
        t.Fatalf("expected the pipe refused as no regular object, got %v %v", exists, existsErr)
    }
}

func TestLocalStorage_StatRefusesANamedPipeWithoutOpeningIt(t *testing.T) {
    base := t.TempDir()
    local := NewLocalStorage(base, LocalStorageConfig{})
    runtimeInstance := testRuntime()

    if mkfifoErr := syscall.Mkfifo(filepath.Join(base, "pipe"), 0o600); nil != mkfifoErr {
        t.Skipf("mkfifo is not available here: %v", mkfifoErr)
    }

    answered := make(chan error, 1)
    go func() {
        _, statErr := local.Stat(runtimeInstance, "pipe", storagecontract.StatOptions{})
        answered <- statErr
    }()

    select {
    case statErr := <-answered:
        if nil == statErr || false == strings.Contains(statErr.Error(), "not a regular object") {
            t.Fatalf("expected the pipe refused, got %v", statErr)
        }
    case <-time.After(2 * time.Second):
        t.Fatal("expected Stat to answer at once on a named pipe")
    }
}

func TestLocalStorage_ConcurrentPutsOfOneKeyThroughTwoStoragesKeepTheObjectBesideItsOwnContentType(t *testing.T) {
    base := t.TempDir()
    storageBySize := map[int64]*LocalStorage{1: NewLocalStorage(base, LocalStorageConfig{}), 2: NewLocalStorage(base, LocalStorageConfig{})}
    contentTypeBySize := map[int64]string{1: "text/one", 2: "text/two"}
    runtimeInstance := testRuntime()

    for round := 0; 300 > round; round++ {
        waitGroup := sync.WaitGroup{}
        for size, local := range storageBySize {
            waitGroup.Add(1)
            go func(size int64, local *LocalStorage) {
                defer waitGroup.Done()

                if putErr := local.Put(runtimeInstance, "labels/awb-1.txt", strings.NewReader(strings.Repeat("x", int(size))), size, storagecontract.PutOptions{ContentType: contentTypeBySize[size]}); nil != putErr {
                    t.Errorf("put: %v", putErr)
                }
            }(size, local)
        }
        waitGroup.Wait()

        objectInfo, statErr := storageBySize[1].Stat(runtimeInstance, "labels/awb-1.txt", storagecontract.StatOptions{})
        if nil != statErr || contentTypeBySize[objectInfo.Size] != objectInfo.ContentType {
            t.Fatalf("round %d: expected the content type of the stored %d bytes, got %q (%v)", round, objectInfo.Size, objectInfo.ContentType, statErr)
        }
    }
}

func TestLocalStorage_AKeyLockFileHeldPastLockWaitTimeoutRefusesPutAndDeleteNamingTheField(t *testing.T) {
    base := t.TempDir()
    local := NewLocalStorage(base, LocalStorageConfig{LockWaitTimeout: bound.Of(time.Duration(0))})
    runtimeInstance := testRuntime()

    if putErr := local.Put(runtimeInstance, "labels/a.txt", strings.NewReader("old"), 3, storagecontract.PutOptions{}); nil != putErr {
        t.Fatalf("put: %v", putErr)
    }

    held, holdErr := internal.TryExclusiveFileLock(filepath.Join(base, storageLockKey("labels/a.txt")), 0o600)
    if nil != holdErr {
        t.Fatalf("hold: %v", holdErr)
    }

    putErr := local.Put(runtimeInstance, "labels/a.txt", strings.NewReader("new!"), 4, storagecontract.PutOptions{})
    if false == errors.Is(putErr, ErrLocalStorageKeyLocked) || "LocalStorageConfig.LockWaitTimeout" != exception.FromError(putErr).Context()["field"] {
        t.Fatalf("expected the put refused naming the field, got %v", putErr)
    }

    deleteErr := local.Delete(runtimeInstance, "labels/a.txt", storagecontract.DeleteOptions{})
    if false == errors.Is(deleteErr, ErrLocalStorageKeyLocked) {
        t.Fatalf("expected the delete refused, got %v", deleteErr)
    }

    entries, readErr := os.ReadDir(filepath.Join(base, "labels"))
    if nil != readErr || 2 != len(entries) {
        t.Fatalf("expected the object and the held lock file alone, got %v (%v)", entries, readErr)
    }

    object, getErr := local.Get(runtimeInstance, "labels/a.txt", storagecontract.GetOptions{})
    if nil != getErr {
        t.Fatalf("get: %v", getErr)
    }
    content, _ := io.ReadAll(object.Body)
    _ = object.Body.Close()
    if "old" != string(content) {
        t.Fatalf("expected the previous object kept, got %q", content)
    }

    _ = held.Close()

    if putErr := local.Put(runtimeInstance, "labels/a.txt", strings.NewReader("new!"), 4, storagecontract.PutOptions{}); nil != putErr {
        t.Fatalf("expected the put once the lock is free, got %v", putErr)
    }
}

const localStorageLockHolderEnvironmentKey = "MELODY_STORAGE_TEST_LOCK_HOLDER"

func TestLocalStorage_KeyLockHolderProcess(t *testing.T) {
    lockPath := os.Getenv(localStorageLockHolderEnvironmentKey)
    if "" == lockPath {
        t.Skip("the lock holder of TestLocalStorage_PutWaitsForAnotherProcessHoldingTheKeyLock")
    }

    held, holdErr := internal.TryExclusiveFileLock(lockPath, 0o600)
    if nil != holdErr {
        t.Fatalf("hold: %v", holdErr)
    }
    defer held.Close()

    _, _ = os.Stdout.WriteString("held\n")
    _, _ = io.Copy(io.Discard, os.Stdin)
}

func TestLocalStorage_PutWaitsForAnotherProcessHoldingTheKeyLock(t *testing.T) {
    base := t.TempDir()
    runtimeInstance := testRuntime()

    if mkdirErr := os.Mkdir(filepath.Join(base, "labels"), 0o750); nil != mkdirErr {
        t.Fatalf("mkdir: %v", mkdirErr)
    }

    command := exec.Command(os.Args[0], "-test.run=^TestLocalStorage_KeyLockHolderProcess$")
    command.Env = append(os.Environ(), localStorageLockHolderEnvironmentKey+"="+filepath.Join(base, storageLockKey("labels/a.txt")))
    holderInput, inputErr := command.StdinPipe()
    if nil != inputErr {
        t.Fatalf("stdin: %v", inputErr)
    }
    holderOutput, outputErr := command.StdoutPipe()
    if nil != outputErr {
        t.Fatalf("stdout: %v", outputErr)
    }
    if startErr := command.Start(); nil != startErr {
        t.Fatalf("start: %v", startErr)
    }
    defer func() {
        _ = holderInput.Close()
        _ = command.Wait()
    }()

    line, _ := bufio.NewReader(holderOutput).ReadString('\n')
    if "held\n" != line {
        t.Fatalf("expected the holder to hold the lock, got %q", line)
    }

    refusing := NewLocalStorage(base, LocalStorageConfig{LockWaitTimeout: bound.Of(time.Duration(0))})
    if putErr := refusing.Put(runtimeInstance, "labels/a.txt", strings.NewReader("a"), 1, storagecontract.PutOptions{}); false == errors.Is(putErr, ErrLocalStorageKeyLocked) {
        t.Fatalf("expected the other process's lock to refuse the put, got %v", putErr)
    }

    waiting := NewLocalStorage(base, LocalStorageConfig{LockWaitTimeout: bound.Of(10 * time.Second)})
    answered := make(chan error, 1)
    go func() {
        answered <- waiting.Put(runtimeInstance, "labels/a.txt", strings.NewReader("b"), 1, storagecontract.PutOptions{ContentType: "text/b"})
    }()

    select {
    case putErr := <-answered:
        t.Fatalf("expected the put to wait for the other process, got %v", putErr)
    case <-time.After(200 * time.Millisecond):
    }

    _ = holderInput.Close()

    select {
    case putErr := <-answered:
        if nil != putErr {
            t.Fatalf("expected the put once the other process released, got %v", putErr)
        }
    case <-time.After(10 * time.Second):
        t.Fatalf("the put still waits after the other process released")
    }

    objectInfo, statErr := waiting.Stat(runtimeInstance, "labels/a.txt", storagecontract.StatOptions{})
    if nil != statErr || "text/b" != objectInfo.ContentType {
        t.Fatalf("expected the waiting put stored, got %+v (%v)", objectInfo, statErr)
    }
}

func TestLocalStorage_PutAndDeleteLeaveNoLockFile(t *testing.T) {
    base := t.TempDir()
    local := NewLocalStorage(base, LocalStorageConfig{})
    runtimeInstance := testRuntime()

    if putErr := local.Put(runtimeInstance, "a/b/c.txt", strings.NewReader("c"), 1, storagecontract.PutOptions{ContentType: "text/plain"}); nil != putErr {
        t.Fatalf("put: %v", putErr)
    }

    entries, _ := os.ReadDir(filepath.Join(base, "a", "b"))
    for _, entry := range entries {
        if true == isStorageLockObjectName(entry.Name()) {
            t.Fatalf("expected no lock file after the put, got %s", entry.Name())
        }
    }

    if deleteErr := local.Delete(runtimeInstance, "a/b/c.txt", storagecontract.DeleteOptions{}); nil != deleteErr {
        t.Fatalf("delete: %v", deleteErr)
    }

    if remaining, _ := os.ReadDir(base); 0 != len(remaining) {
        t.Fatalf("expected the emptied directories removed, got %v", remaining)
    }

    if deleteErr := local.Delete(runtimeInstance, "missing/x.txt", storagecontract.DeleteOptions{}); nil != deleteErr {
        t.Fatalf("expected the delete of a key under a missing directory answered nil, got %v", deleteErr)
    }
}

func TestLocalStorage_AKeySpelledLikeALockFileIsRefused(t *testing.T) {
    local := NewLocalStorage(t.TempDir(), LocalStorageConfig{})

    lockName := filepath.Base(storageLockKey("a.txt"))
    for _, key := range []string{lockName, "d/" + lockName, lockName + "/x"} {
        _, statErr := local.Stat(testRuntime(), key, storagecontract.StatOptions{})
        if nil == statErr || false == strings.Contains(statErr.Error(), "lock file") {
            t.Fatalf("expected %q refused as a lock file, got %v", key, statErr)
        }
    }
}

func TestLocalStorage_TheSweepRemovesAFreeLockFileAndKeepsAHeldOne(t *testing.T) {
    base := t.TempDir()
    local := NewLocalStorage(base, LocalStorageConfig{})

    if mkdirErr := os.Mkdir(filepath.Join(base, "d"), 0o750); nil != mkdirErr {
        t.Fatalf("mkdir: %v", mkdirErr)
    }

    freePath := filepath.Join(base, storageLockKey("d/x"))
    if writeErr := os.WriteFile(freePath, nil, 0o600); nil != writeErr {
        t.Fatalf("write: %v", writeErr)
    }

    heldPath := filepath.Join(base, storageLockKey("d/y"))
    held, holdErr := internal.TryExclusiveFileLock(heldPath, 0o600)
    if nil != holdErr {
        t.Fatalf("hold: %v", holdErr)
    }
    defer held.Close()

    if putErr := local.Put(testRuntime(), "d/z", strings.NewReader("z"), 1, storagecontract.PutOptions{}); nil != putErr {
        t.Fatalf("put: %v", putErr)
    }

    if _, statErr := os.Stat(freePath); false == os.IsNotExist(statErr) {
        t.Fatalf("expected the free lock file swept, got %v", statErr)
    }

    if _, statErr := os.Stat(heldPath); nil != statErr {
        t.Fatalf("expected the held lock file kept, got %v", statErr)
    }
}

func TestLocalStorage_APanicWhileTheKeyIsLockedReleasesIt(t *testing.T) {
    base := t.TempDir()
    local := NewLocalStorage(base, LocalStorageConfig{LockWaitTimeout: bound.Of(time.Duration(0))})

    root, rootErr := os.OpenRoot(base)
    if nil != rootErr {
        t.Fatalf("root: %v", rootErr)
    }
    defer root.Close()

    func() {
        defer func() {
            _ = recover()
        }()

        _ = local.withKeyLock(root, "a.txt", "a.txt", func() {
            panic("inside the critical section")
        })
    }()

    answered := make(chan error, 1)
    go func() {
        answered <- local.Put(testRuntime(), "a.txt", strings.NewReader("a"), 1, storagecontract.PutOptions{})
    }()

    select {
    case putErr := <-answered:
        if nil != putErr {
            t.Fatalf("expected the key usable after the panic, got %v", putErr)
        }
    case <-time.After(5 * time.Second):
        t.Fatalf("the key stayed locked after the panic")
    }
}
