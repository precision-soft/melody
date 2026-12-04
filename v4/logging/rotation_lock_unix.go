//go:build unix

package logging

import (
    "errors"
    "os"

    "golang.org/x/sys/unix"

    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

/* RotationSupported answers whether the journal rotates itself on this platform: on unix, where an open journal can be renamed and flock excludes every other writer. */
const RotationSupported = true

const rotationLockAttempts = 8

/* acquireRotationLock takes flock's exclusive lock on a descriptor of its own, which excludes every other open of the file, in this process or another, where fcntl's locks belong to the process; closing the descriptor releases it. Without wait a lock another holder has answers errRotationLockBusy at once. A lock granted on a file other than the one the path names, removed or replaced while it was awaited, is dropped and taken again on the file the path names. */
func acquireRotationLock(lockPath string, fileMode os.FileMode, wait bool) (*os.File, error) {
    for attempt := 1; ; attempt++ {
        lockFile, openErr := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, fileMode)
        if nil != openErr {
            return nil, exception.NewError("failed to open the log rotation lock", exceptioncontract.Context{"path": lockPath}, openErr)
        }

        lockErr := flockDescriptor(lockFile, wait)
        if nil != lockErr {
            _ = lockFile.Close()

            if true == errors.Is(lockErr, unix.EWOULDBLOCK) {
                return nil, errRotationLockBusy
            }

            return nil, exception.NewError("failed to take the log rotation lock", exceptioncontract.Context{"path": lockPath}, lockErr)
        }

        lockedInfo, lockedStatErr := lockFile.Stat()
        pathInfo, pathStatErr := os.Stat(lockPath)
        if nil == lockedStatErr && nil == pathStatErr && true == os.SameFile(lockedInfo, pathInfo) {
            return lockFile, nil
        }

        _ = lockFile.Close()

        if nil != lockedStatErr {
            return nil, exception.NewError("failed to take the log rotation lock", exceptioncontract.Context{"path": lockPath}, lockedStatErr)
        }

        if rotationLockAttempts <= attempt {
            return nil, exception.NewError("failed to take the log rotation lock, the lock file kept changing under it", exceptioncontract.Context{"path": lockPath, "attempts": attempt}, pathStatErr)
        }
    }
}

func flockDescriptor(lockFile *os.File, wait bool) error {
    rawConnection, connectionErr := lockFile.SyscallConn()
    if nil != connectionErr {
        return connectionErr
    }

    how := unix.LOCK_EX
    if false == wait {
        how |= unix.LOCK_NB
    }

    var flockErr error

    controlErr := rawConnection.Control(func(descriptor uintptr) {
        for {
            flockErr = unix.Flock(int(descriptor), how)
            if false == errors.Is(flockErr, unix.EINTR) {
                return
            }
        }
    })

    return errors.Join(controlErr, flockErr)
}
