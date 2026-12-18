package internal

import (
    "errors"
)

/* ErrExclusiveFileLockBusy is the answer of TryExclusiveFileLock when another holder has the lock. */
var ErrExclusiveFileLockBusy = errors.New("the exclusive file lock is held by another holder")
