//go:build unix

package cron

import (
    "errors"
    "fmt"
    "os"
    "path/filepath"
    "strconv"
    "strings"
    "syscall"

    "golang.org/x/sys/unix"
)

/* directoryOwner answers the uid and gid owning a directory, false where the platform does not report them */
func directoryOwner(information os.FileInfo) (string, string, bool) {
    status, isStatus := information.Sys().(*syscall.Stat_t)
    if false == isStatus {
        return "", "", false
    }

    return strconv.FormatUint(uint64(status.Uid), 10), strconv.FormatUint(uint64(status.Gid), 10), true
}

/* logDirectoryChown hands an open directory to a user through its descriptor, a door so a pin drives it without running as root */
var logDirectoryChown = func(directory string, descriptor int, userId int, groupId int) error {
    return unix.Fchown(descriptor, userId, groupId)
}

/* every component, an existing one too, is opened with O_NOFOLLOW, so a link planted anywhere in the path is never followed */
func makeDirectoriesBelow(root string, directory string, mode os.FileMode, hand func(directory string, descriptor int) error) error {
    relative, relativeErr := filepath.Rel(root, directory)
    if nil != relativeErr {
        return relativeErr
    }

    if "." == relative {
        return nil
    }

    parent, openErr := unix.Open(root, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
    if nil != openErr {
        return fmt.Errorf("open %s: %w", root, openErr)
    }

    current := root
    for _, name := range strings.Split(relative, string(filepath.Separator)) {
        current = filepath.Join(current, name)

        created := false
        child, childErr := unix.Openat(parent, name, directoryOpenFlags, 0)
        if true == errors.Is(childErr, unix.ENOENT) {
            mkdirErr := unix.Mkdirat(parent, name, uint32(mode.Perm()))
            if nil != mkdirErr && false == errors.Is(mkdirErr, unix.EEXIST) {
                _ = unix.Close(parent)

                return fmt.Errorf("mkdir %s: %w", current, mkdirErr)
            }

            created = nil == mkdirErr
            child, childErr = unix.Openat(parent, name, directoryOpenFlags, 0)
        }

        _ = unix.Close(parent)

        if nil != childErr {
            if true == errors.Is(childErr, unix.ELOOP) || true == errors.Is(childErr, unix.ENOTDIR) {
                return fmt.Errorf("%s: %w", current, ErrLogDirectoryReplaced)
            }

            return fmt.Errorf("open %s: %w", current, childErr)
        }

        if true == created {
            if handErr := hand(current, child); nil != handErr {
                _ = unix.Close(child)

                return handErr
            }
        }

        parent = child
    }

    return unix.Close(parent)
}

const directoryOpenFlags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
