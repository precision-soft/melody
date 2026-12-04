//go:build !unix

package logging

import (
    "os"
)

/* RotationSupported answers whether the journal rotates itself on this platform: outside unix an open journal cannot be renamed and no advisory lock excludes another writer, so the rotation is off, MaxBytes defaults to unlimited and a size or an age set is refused; an external tool rotates the journal. */
const RotationSupported = false

func acquireRotationLock(lockPath string, fileMode os.FileMode, wait bool) (*os.File, error) {
    return nil, errRotationUnsupported
}
