//go:build !unix

package cron

import (
    "errors"
    "fmt"
    "io/fs"
    "os"
    "path/filepath"
    "strings"
)

func directoryOwner(information os.FileInfo) (string, string, bool) {
    return "", "", false
}

var logDirectoryChown = func(directory string, descriptor int, userId int, groupId int) error {
    return errors.New("cron: handing a directory to a user needs unix ownership")
}

var logDirectoryStatus = func(descriptor int) (int, int, uint32, error) {
    return 0, 0, 0, errors.New("cron: reading a directory's owner needs unix ownership")
}

/* nothing is handed nor judged on a platform without unix ownership */
func makeDirectoriesBelow(root string, directory string, mode os.FileMode, hand func(directory string, descriptor int) error, judgeExisting func(directory string, descriptor int) error) error {
    relative, relativeErr := filepath.Rel(root, directory)
    if nil != relativeErr {
        return relativeErr
    }

    if "." == relative {
        return nil
    }

    current := root
    for _, name := range strings.Split(relative, string(filepath.Separator)) {
        current = filepath.Join(current, name)

        if mkdirErr := os.Mkdir(current, mode); nil != mkdirErr && false == errors.Is(mkdirErr, fs.ErrExist) {
            return fmt.Errorf("mkdir %s: %w", current, mkdirErr)
        }

        information, statErr := os.Lstat(current)
        if nil != statErr {
            return fmt.Errorf("stat %s: %w", current, statErr)
        }

        if 0 != information.Mode()&fs.ModeSymlink || false == information.IsDir() {
            return fmt.Errorf("%s: %w", current, ErrLogDirectoryReplaced)
        }
    }

    return nil
}
