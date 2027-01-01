//go:build !unix

package internal

import (
    "os"
)

/* ExclusiveFileLockSupported answers whether TryExclusiveFileLock excludes another holder on this platform: outside unix no advisory lock is taken. */
const ExclusiveFileLockSupported = false

/* TryExclusiveFileLock takes no lock outside unix and answers a nil file. */
func TryExclusiveFileLock(path string, fileMode os.FileMode) (*os.File, error) {
    return nil, nil
}

/* TryExclusiveLockOfOpenFile takes no lock outside unix. */
func TryExclusiveLockOfOpenFile(file *os.File) error {
    return nil
}
