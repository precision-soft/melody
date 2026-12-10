package atomicfile

import (
    "errors"
    "os"
    "path/filepath"
    "strings"
    "testing"

    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

func temporaryLeftovers(t *testing.T, directory string) []string {
    t.Helper()

    entries, readErr := os.ReadDir(directory)
    if nil != readErr {
        t.Fatalf("read dir: %v", readErr)
    }

    leftovers := make([]string, 0)
    for _, entry := range entries {
        if true == strings.HasSuffix(entry.Name(), ".tmp") {
            leftovers = append(leftovers, entry.Name())
        }
    }

    return leftovers
}

func TestWrite_ReplacesTheDestinationAndLeavesNoTemporaryBehind(t *testing.T) {
    directory := t.TempDir()
    path := filepath.Join(directory, "artifact.json")

    if writeErr := os.WriteFile(path, []byte("before"), 0o644); nil != writeErr {
        t.Fatalf("seed: %v", writeErr)
    }

    if writeErr := Write(path, []byte("after"), WriteConfig{}); nil != writeErr {
        t.Fatalf("write: %v", writeErr)
    }

    if content, _ := os.ReadFile(path); "after" != string(content) {
        t.Fatalf("expected the new content, got %q", content)
    }

    if leftovers := temporaryLeftovers(t, directory); 0 != len(leftovers) {
        t.Fatalf("expected no temporary file, got %v", leftovers)
    }
}

func TestWrite_AFailedRenameLeavesTheDestinationAsItWasAndNoTemporaryBehind(t *testing.T) {
    directory := t.TempDir()
    path := filepath.Join(directory, "artifact.json")

    if writeErr := os.WriteFile(path, []byte("before"), 0o644); nil != writeErr {
        t.Fatalf("seed: %v", writeErr)
    }

    previous := renameFile
    t.Cleanup(func() { renameFile = previous })
    renameFile = func(source string, destination string) error {
        return errors.New("rename refused")
    }

    if writeErr := Write(path, []byte("after"), WriteConfig{}); nil == writeErr || true == errors.Is(writeErr, ErrDirectorySync) {
        t.Fatalf("expected the rename failure, got %v", writeErr)
    }

    if content, _ := os.ReadFile(path); "before" != string(content) {
        t.Fatalf("expected the destination untouched, got %q", content)
    }

    if leftovers := temporaryLeftovers(t, directory); 0 != len(leftovers) {
        t.Fatalf("expected no temporary file, got %v", leftovers)
    }
}

func TestWrite_AFailedFileSyncLeavesTheDestinationAsItWasAndNoTemporaryBehind(t *testing.T) {
    directory := t.TempDir()
    path := filepath.Join(directory, "artifact.json")

    if writeErr := os.WriteFile(path, []byte("before"), 0o644); nil != writeErr {
        t.Fatalf("seed: %v", writeErr)
    }

    previous := syncFile
    t.Cleanup(func() { syncFile = previous })
    syncFile = func(file *os.File) error {
        return errors.New("fsync refused")
    }

    if writeErr := Write(path, []byte("after"), WriteConfig{}); nil == writeErr {
        t.Fatal("expected the fsync failure")
    }

    if content, _ := os.ReadFile(path); "before" != string(content) {
        t.Fatalf("expected the destination untouched, got %q", content)
    }

    if leftovers := temporaryLeftovers(t, directory); 0 != len(leftovers) {
        t.Fatalf("expected no temporary file, got %v", leftovers)
    }
}

func TestWrite_KeepsTheModeOfAnExistingDestination(t *testing.T) {
    directory := t.TempDir()
    path := filepath.Join(directory, "secret.json")

    if writeErr := os.WriteFile(path, []byte("before"), 0o600); nil != writeErr {
        t.Fatalf("seed: %v", writeErr)
    }
    _ = os.Chmod(path, 0o600)

    if writeErr := Write(path, []byte("after"), WriteConfig{NewFileMode: 0o644}); nil != writeErr {
        t.Fatalf("write: %v", writeErr)
    }

    if info, _ := os.Stat(path); 0o600 != info.Mode().Perm() {
        t.Fatalf("expected the destination's 0600 kept, got %v", info.Mode().Perm())
    }
}

func TestWrite_ANewDestinationTakesTheNewFileModeOrTheDefault(t *testing.T) {
    directory := t.TempDir()

    configured := filepath.Join(directory, "configured")
    if writeErr := Write(configured, []byte("x"), WriteConfig{NewFileMode: 0o604}); nil != writeErr {
        t.Fatalf("write: %v", writeErr)
    }

    if info, _ := os.Stat(configured); 0o604 != info.Mode().Perm() {
        t.Fatalf("expected the configured 0604, got %v", info.Mode().Perm())
    }

    defaulted := filepath.Join(directory, "defaulted")
    if writeErr := Write(defaulted, []byte("x"), WriteConfig{}); nil != writeErr {
        t.Fatalf("write: %v", writeErr)
    }

    if info, _ := os.Stat(defaulted); DefaultNewFileMode != info.Mode().Perm() {
        t.Fatalf("expected the default %v, got %v", DefaultNewFileMode, info.Mode().Perm())
    }
}

func TestWrite_SyncsTheFileBeforeTheRenameAndTheDirectoryAfter(t *testing.T) {
    directory := t.TempDir()
    path := filepath.Join(directory, "artifact.json")

    steps := make([]string, 0)

    previousSyncFile, previousRename, previousSyncDirectory := syncFile, renameFile, syncDirectory
    t.Cleanup(func() { syncFile, renameFile, syncDirectory = previousSyncFile, previousRename, previousSyncDirectory })

    syncFile = func(file *os.File) error {
        steps = append(steps, "file sync")
        return previousSyncFile(file)
    }
    renameFile = func(source string, destination string) error {
        steps = append(steps, "rename")
        return previousRename(source, destination)
    }
    syncDirectory = func(syncedDirectory string) error {
        if directory != syncedDirectory {
            t.Fatalf("expected the destination's directory synced, got %s", syncedDirectory)
        }
        steps = append(steps, "directory sync")
        return previousSyncDirectory(syncedDirectory)
    }

    if writeErr := Write(path, []byte("after"), WriteConfig{}); nil != writeErr {
        t.Fatalf("write: %v", writeErr)
    }

    if "file sync,rename,directory sync" != strings.Join(steps, ",") {
        t.Fatalf("expected file sync, rename, directory sync, got %v", steps)
    }

    steps = steps[:0]
    if writeErr := Write(path, []byte("again"), WriteConfig{DirectorySyncDisabled: true}); nil != writeErr {
        t.Fatalf("write: %v", writeErr)
    }

    if "file sync,rename" != strings.Join(steps, ",") {
        t.Fatalf("expected no directory sync when disabled, got %v", steps)
    }
}

func TestWrite_AFailedDirectorySyncIsMarkedAndLeavesTheDestinationInPlace(t *testing.T) {
    directory := t.TempDir()
    path := filepath.Join(directory, "artifact.json")

    previous := syncDirectory
    t.Cleanup(func() { syncDirectory = previous })
    syncDirectory = func(path string) error {
        return errors.New("fsync refused")
    }

    writeErr := Write(path, []byte("after"), WriteConfig{})
    if false == errors.Is(writeErr, ErrDirectorySync) || "the directory entry could not be fsynced after the rename: fsync refused" != writeErr.Error() {
        t.Fatalf("expected the directory sync marker, got %v", writeErr)
    }

    var provider exceptioncontract.ContextProvider
    if false == errors.As(writeErr, &provider) || path != provider.Context()["path"] || directory != provider.Context()["directory"] {
        t.Fatalf("expected the failure to name the path and its directory, got %v", provider)
    }

    if content, _ := os.ReadFile(path); "after" != string(content) {
        t.Fatalf("expected the destination in place, got %q", content)
    }
}

func TestWrite_TheTemporaryFileCarriesTheConfiguredPattern(t *testing.T) {
    directory := t.TempDir()
    path := filepath.Join(directory, "artifact.json")

    var seen string
    previous := renameFile
    t.Cleanup(func() { renameFile = previous })
    renameFile = func(source string, destination string) error {
        seen = filepath.Base(source)
        return previous(source, destination)
    }

    if writeErr := Write(path, []byte("x"), WriteConfig{TemporaryPattern: ".melody-cron-*.tmp"}); nil != writeErr {
        t.Fatalf("write: %v", writeErr)
    }

    if false == strings.HasPrefix(seen, ".melody-cron-") {
        t.Fatalf("expected the configured prefix, got %s", seen)
    }
}

/* a basename of 255 bytes is the longest a path component admits; the temporary file beside it must fit the same component */
func TestWrite_ReplacesADestinationWhoseBasenameFillsTheFilesystemComponent(t *testing.T) {
    directory := t.TempDir()
    path := filepath.Join(directory, strings.Repeat("a", 250)+".json")

    for _, payload := range []string{"first", "second"} {
        if writeErr := Write(path, []byte(payload), WriteConfig{}); nil != writeErr {
            t.Fatalf("write: %v", writeErr)
        }
    }

    if content, _ := os.ReadFile(path); "second" != string(content) {
        t.Fatalf("expected the second content, got %q", content)
    }
}

func TestWrite_ATemporaryNameAlreadyTakenIsNeverOpenedAndTheNextNameIsTried(t *testing.T) {
    directory := t.TempDir()
    destination := filepath.Join(directory, "artifact.json")

    taken := filepath.Join(directory, ".artifact-0000000000000000.tmp")
    if writeErr := os.WriteFile(taken, []byte("planted"), 0o600); nil != writeErr {
        t.Fatalf("plant: %v", writeErr)
    }

    attempt := byte(0)
    previous := readRandom
    t.Cleanup(func() { readRandom = previous })
    readRandom = func(randomBytes []byte) (int, error) {
        for index := range randomBytes {
            randomBytes[index] = attempt
        }
        attempt++

        return len(randomBytes), nil
    }

    if writeErr := Write(destination, []byte("payload"), WriteConfig{TemporaryPattern: ".artifact-*.tmp"}); nil != writeErr {
        t.Fatalf("write: %v", writeErr)
    }

    if content, readErr := os.ReadFile(taken); nil != readErr || "planted" != string(content) {
        t.Fatalf("expected the file under the taken name left as it was, got %q, %v", content, readErr)
    }

    if content, _ := os.ReadFile(destination); "payload" != string(content) {
        t.Fatalf("expected the destination written through the next name, got %q", content)
    }
}

func TestWrite_ATemporaryPatternWithAPathSeparatorIsRefusedNamingTheField(t *testing.T) {
    directory := t.TempDir()
    if mkdirErr := os.Mkdir(filepath.Join(directory, "nested"), 0o700); nil != mkdirErr {
        t.Fatalf("mkdir: %v", mkdirErr)
    }

    for _, pattern := range []string{"nested/.artifact-*.tmp", "nested" + string(os.PathSeparator) + ".artifact-*.tmp"} {
        file, createErr := createTemporaryFile(directory, pattern, 0o600)
        if nil != file {
            _ = file.Close()
        }

        if nil == createErr || "WriteConfig.TemporaryPattern" != exception.FromError(createErr).Context()["field"] {
            t.Fatalf("expected %q refused naming the field, got %v", pattern, createErr)
        }
    }

    if entries, _ := os.ReadDir(filepath.Join(directory, "nested")); 0 != len(entries) {
        t.Fatalf("expected nothing written under the nested directory, got %d entries", len(entries))
    }
}
