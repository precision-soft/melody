//go:build unix

package internal

import (
    "errors"
    "os"

    "golang.org/x/sys/unix"
)

/* ExclusiveFileLockSupported answers whether TryExclusiveFileLock excludes another holder on this platform: on unix, through flock. */
const ExclusiveFileLockSupported = true

/* TryExclusiveFileLock opens or creates the file at path and takes flock's exclusive lock on a descriptor of its own, without waiting, which excludes every other open of the file in this process or another; closing the answered file releases it. A lock another holder has answers ErrExclusiveFileLockBusy. */
func TryExclusiveFileLock(path string, fileMode os.FileMode) (*os.File, error) {
    lockFile, openErr := os.OpenFile(path, os.O_CREATE|os.O_RDWR, fileMode)
    if nil != openErr {
        return nil, openErr
    }

    rawConnection, connectionErr := lockFile.SyscallConn()
    if nil != connectionErr {
        _ = lockFile.Close()

        return nil, connectionErr
    }

    var flockErr error
    controlErr := rawConnection.Control(func(descriptor uintptr) {
        for {
            flockErr = unix.Flock(int(descriptor), unix.LOCK_EX|unix.LOCK_NB)
            if false == errors.Is(flockErr, unix.EINTR) {
                return
            }
        }
    })

    if nil != controlErr || nil != flockErr {
        _ = lockFile.Close()

        if true == errors.Is(flockErr, unix.EWOULDBLOCK) {
            return nil, ErrExclusiveFileLockBusy
        }

        return nil, errors.Join(controlErr, flockErr)
    }

    return lockFile, nil
}
