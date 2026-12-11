package atomicfile

import (
    "crypto/rand"
    "encoding/hex"
    "errors"
    "fmt"
    "io/fs"
    "os"
    "path/filepath"
    "strings"

    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

/* DefaultNewFileMode is the permission a destination that does not exist yet is created with when WriteConfig.NewFileMode is left out. */
const DefaultNewFileMode = os.FileMode(0o640)

/* DefaultTemporaryPattern is the os.CreateTemp pattern of the temporary file when WriteConfig.TemporaryPattern is left out. */
const DefaultTemporaryPattern = ".melody-atomicfile-*.tmp"

/* ErrDirectorySync marks the one failure of Write that leaves the destination whole: the rename landed and only the directory fsync that makes it durable failed, so a caller may report it as a warning rather than run again. */
var ErrDirectorySync = errors.New("the directory entry could not be fsynced after the rename")

/* WriteConfig is what one Write declares beside the path and the payload; the zero value is the default. */
type WriteConfig struct {
    /* NewFileMode is the permission a destination that does not exist yet is created with, DefaultNewFileMode when left out. */
    NewFileMode os.FileMode

    /* TemporaryPattern is the os.CreateTemp pattern of the temporary file written beside the destination, DefaultTemporaryPattern when left out; a caller that sweeps its own leftovers names them through it. */
    TemporaryPattern string

    /* DirectorySyncDisabled skips the fsync of the destination's directory after the rename, for a filesystem that refuses it; the rename is then not durable across a crash. */
    DirectorySyncDisabled bool
}

/* the steps a test replaces to fail or to observe one of them */
var (
    syncFile      = func(file *os.File) error { return file.Sync() }
    renameFile    = os.Rename
    syncDirectory = syncDirectoryAt
    readRandom    = rand.Read
)

/* Write replaces the file at path with the payload through a fsynced temporary file renamed over it; see .documentation/package/ATOMICFILE.md. */
func Write(path string, payload []byte, config WriteConfig) error {
    directory := filepath.Dir(path)

    temporaryPattern := config.TemporaryPattern
    if "" == temporaryPattern {
        temporaryPattern = DefaultTemporaryPattern
    }

    existingMode, destinationExists := existingFileMode(path)
    createMode := existingMode
    if false == destinationExists {
        createMode = newFileModeOf(config.NewFileMode)
    }

    /* the temporary name does not carry the destination's basename, which may fill the 255 bytes of a path component on its own */
    temporaryFile, createErr := createTemporaryFile(directory, temporaryPattern, createMode)
    if nil != createErr {
        return exception.NewError("could not create the temporary file beside the destination", exceptioncontract.Context{"path": path}, createErr)
    }

    temporaryPath := temporaryFile.Name()
    renamed := false
    defer func() {
        if false == renamed {
            _ = os.Remove(temporaryPath)
        }
    }()

    if _, writeErr := temporaryFile.Write(payload); nil != writeErr {
        _ = temporaryFile.Close()

        return exception.NewError("could not write the temporary file", exceptioncontract.Context{"path": path, "temporaryPath": temporaryPath}, writeErr)
    }

    /* the bytes reach the disk before the rename, so a crash cannot publish an empty file */
    if syncErr := syncFile(temporaryFile); nil != syncErr {
        _ = temporaryFile.Close()

        return exception.NewError("could not fsync the temporary file", exceptioncontract.Context{"path": path, "temporaryPath": temporaryPath}, syncErr)
    }

    if closeErr := temporaryFile.Close(); nil != closeErr {
        return exception.NewError("could not close the temporary file", exceptioncontract.Context{"path": path, "temporaryPath": temporaryPath}, closeErr)
    }

    /* a new file keeps the mode the umask left at its creation; only an existing destination's bits are put back exactly */
    if true == destinationExists {
        if chmodErr := os.Chmod(temporaryPath, existingMode); nil != chmodErr {
            return exception.NewError(
                "could not set the mode of the temporary file",
                exceptioncontract.Context{"path": path, "temporaryPath": temporaryPath, "mode": fmt.Sprintf("%#o", existingMode)},
                chmodErr,
            )
        }
    }

    if renameErr := renameFile(temporaryPath, path); nil != renameErr {
        return exception.NewError("could not rename the temporary file over the destination", exceptioncontract.Context{"path": path, "temporaryPath": temporaryPath}, renameErr)
    }

    renamed = true

    if true == config.DirectorySyncDisabled {
        return nil
    }

    if directorySyncErr := syncDirectory(directory); nil != directorySyncErr {
        return &directorySyncError{path: path, directory: directory, causeErr: directorySyncErr}
    }

    return nil
}

/* directorySyncError keeps the text a caller printing the error shows and names the path through its context, as every other failure of Write does */
type directorySyncError struct {
    path      string
    directory string
    causeErr  error
}

func (instance *directorySyncError) Error() string {
    return fmt.Sprintf("%s: %s", ErrDirectorySync.Error(), instance.causeErr.Error())
}

func (instance *directorySyncError) Unwrap() []error {
    return []error{ErrDirectorySync, instance.causeErr}
}

func (instance *directorySyncError) Context() exceptioncontract.Context {
    return exceptioncontract.Context{"path": instance.path, "directory": instance.directory}
}

func existingFileMode(path string) (os.FileMode, bool) {
    info, statErr := os.Stat(path)
    if nil != statErr {
        return 0, false
    }

    return info.Mode().Perm(), true
}

func newFileModeOf(newFileMode os.FileMode) os.FileMode {
    if 0 == newFileMode {
        return DefaultNewFileMode
    }

    return newFileMode.Perm()
}

/* createTemporaryFile is os.CreateTemp with the mode handed to the kernel, which applies the process umask to it */
func createTemporaryFile(directory string, pattern string, mode os.FileMode) (*os.File, error) {
    if true == strings.ContainsRune(pattern, '/') || true == strings.ContainsRune(pattern, os.PathSeparator) {
        return nil, exception.NewError("the temporary pattern contains a path separator", exceptioncontract.Context{"field": "WriteConfig.TemporaryPattern", "value": pattern}, nil)
    }

    prefix, suffix := pattern, ""
    if index := strings.LastIndex(pattern, "*"); -1 != index {
        prefix, suffix = pattern[:index], pattern[index+1:]
    }

    for attempt := 0; attempt < temporaryFileAttempts; attempt++ {
        randomBytes := make([]byte, 8)
        if _, randomErr := readRandom(randomBytes); nil != randomErr {
            return nil, randomErr
        }

        file, openErr := os.OpenFile(filepath.Join(directory, prefix+hex.EncodeToString(randomBytes)+suffix), os.O_RDWR|os.O_CREATE|os.O_EXCL, mode)
        if true == errors.Is(openErr, fs.ErrExist) {
            continue
        }

        return file, openErr
    }

    return nil, exception.NewError("could not find a free temporary file name", exceptioncontract.Context{"directory": directory, "attempts": temporaryFileAttempts}, nil)
}

/* a random 64-bit name collides only when another writer took it, so a few attempts suffice */
const temporaryFileAttempts = 16

/* syncDirectoryAt makes the rename itself durable: without it the file's content survives a crash and the directory entry naming it need not. */
func syncDirectoryAt(path string) error {
    directory, openErr := os.Open(path)
    if nil != openErr {
        return openErr
    }

    syncErr := directory.Sync()
    closeErr := directory.Close()

    return errors.Join(syncErr, closeErr)
}
