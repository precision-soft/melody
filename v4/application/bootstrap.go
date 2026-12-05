package application

import (
    "os"

    "github.com/precision-soft/melody/v4/config"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

func ensureRuntimeDirectories(
    projectDirectory string,
    logsDirectory string,
    cacheDirectory string,
    logDirectoryMode os.FileMode,
    cacheDirectoryMode os.FileMode,
) error {
    logsPath := config.AnchorPath(logsDirectory, projectDirectory)

    cachePath := config.AnchorPath(cacheDirectory, projectDirectory)

    runtimeDirectories := []struct {
        path string
        mode os.FileMode
    }{
        {path: logsPath, mode: logDirectoryMode},
        {path: cachePath, mode: cacheDirectoryMode},
    }

    for _, runtimeDirectory := range runtimeDirectories {
        directory := runtimeDirectory.path
        if "" == directory {
            continue
        }

        mkdirAllErr := os.MkdirAll(directory, runtimeDirectory.mode)
        if nil != mkdirAllErr {
            return exception.NewError(
                "failed to create runtime directory",
                exceptioncontract.Context{
                    "directory": directory,
                },
                mkdirAllErr,
            )
        }
    }

    return nil
}
