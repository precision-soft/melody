//go:build !(linux || openbsd || dragonfly || solaris || illumos || aix || darwin || ios || freebsd || netbsd)

package static

import (
    "io/fs"
)

/* sourceChangeTime answers none where the platform reports no inode change time; the size and the modification time key the digest alone */
func sourceChangeTime(fileInfo fs.FileInfo) (int64, bool) {
    return 0, false
}
