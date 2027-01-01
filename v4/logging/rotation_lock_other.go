//go:build !unix

package logging

import (
    "os"
)

/* RotationSupported answers whether the journal rotates itself on this platform. */
const RotationSupported = false

func acquireRotationLock(lockPath string, fileMode os.FileMode, wait bool) (*os.File, error) {
    return nil, errRotationUnsupported
}
