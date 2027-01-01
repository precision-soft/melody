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

func directoryOwner(information os.FileInfo) (string, string, bool) {
    status, isStatus := information.Sys().(*syscall.Stat_t)
    if false == isStatus {
        return "", "", false
    }

    return strconv.FormatUint(uint64(status.Uid), 10), strconv.FormatUint(uint64(status.Gid), 10), true
}

/* a door so a pin drives it without running as root */
var logDirectoryChown = func(directory string, descriptor int, userId int, groupId int) error {
    return unix.Fchown(descriptor, userId, groupId)
}

var logDirectoryStatus = func(descriptor int) (int, int, uint32, error) {
    var status unix.Stat_t
    if statusErr := unix.Fstat(descriptor, &status); nil != statusErr {
        return 0, 0, 0, statusErr
    }

    return int(status.Uid), int(status.Gid), uint32(status.Mode) & 0o7777, nil
}

/* every component is opened with O_NOFOLLOW; hand receives each one it created, judgeExisting an existing leaf */
func makeDirectoriesBelow(root string, directory string, mode os.FileMode, hand func(directory string, descriptor int) error, judgeExisting func(directory string, descriptor int) error) error {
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

        if false == created && filepath.Clean(directory) == current {
            if judgeErr := judgeExisting(current, child); nil != judgeErr {
                _ = unix.Close(child)

                return judgeErr
            }
        }

        parent = child
    }

    return unix.Close(parent)
}

const directoryOpenFlags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
