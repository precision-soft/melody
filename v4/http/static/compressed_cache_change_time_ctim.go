//go:build linux || openbsd || dragonfly || solaris || illumos || aix

package static

import (
    "io/fs"
    "syscall"
)

/* sourceChangeTime is the inode change time a write moves whatever modification time it leaves, so a rewrite restoring the size and the time is still told apart */
func sourceChangeTime(fileInfo fs.FileInfo) (int64, bool) {
    stat, isStat := fileInfo.Sys().(*syscall.Stat_t)
    if false == isStat || nil == stat {
        return 0, false
    }

    return stat.Ctim.Nano(), true
}
