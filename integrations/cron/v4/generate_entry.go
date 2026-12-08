package cron

import (
    "errors"
    "fmt"
    "os"
    "path/filepath"

    melodycli "github.com/precision-soft/melody/v4/cli"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

func expandEntriesForCommand(
    commandName string,
    config *EntryConfig,
    binary string,
    defaultUserName string,
    logsDirectory string,
    requiresLogPath bool,
    ownership *logDirectoryOwnership,
    directoryMode os.FileMode,
) ([]Entry, error) {
    if shellScriptErr := refuseShellScriptArguments(commandName, config); nil != shellScriptErr {
        return nil, shellScriptErr
    }

    user := config.User
    if "" == user {
        user = defaultUserName
    }

    instances, instancesErr := resolveEntryInstances(commandName, config.Instances)
    if nil != instancesErr {
        return nil, instancesErr
    }

    /* a user column runs the entry as that user, so the log directories created for it are that user's */
    logDirectoryOwner := ""
    if nil != ownership && true == ownership.rendersUserColumn {
        logDirectoryOwner = user
    }

    entries := make([]Entry, 0, instances)
    for index := 1; index <= instances; index++ {
        plannedPath, plannedErr := entryLogPath(commandName, config, logsDirectory, instances, index, requiresLogPath)
        if nil != plannedErr {
            return nil, plannedErr
        }

        if refusalErr := ownership.refuseAnotherUsersDirectory(commandName, logDirectoryOwner, plannedPath); nil != refusalErr {
            return nil, refusalErr
        }

        logPath, unownedDirectory, handed, logPathErr := resolveEntryLogPathHandingOver(commandName, config, logsDirectory, instances, index, requiresLogPath, logDirectoryOwner, directoryMode)
        if nil != logPathErr {
            return nil, logPathErr
        }

        ownership.recordHanded(commandName, logDirectoryOwner, handed)

        if "" != unownedDirectory && nil != ownership {
            ownership.unowned = append(ownership.unowned, unownedLogDirectory{command: commandName, directory: unownedDirectory, user: logDirectoryOwner})
        }

        /* Schedule.Defaults mutates in place, so each entry carries its own copy */
        entry := Entry{
            Name:            commandName,
            User:            user,
            Schedule:        copySchedule(config.Schedule),
            Command:         commandLineOf(config),
            LogPath:         logPath,
            DestinationFile: config.DestinationFile,
            InstanceIndex:   index,
            InstanceCount:   instances,
        }

        if 0 == len(config.Command) {
            arguments := []string{commandName}
            if 1 < instances {
                arguments = append(arguments,
                    fmt.Sprintf("--%s=%d", melodycli.MaxInstancesFlagName, instances),
                    fmt.Sprintf("--%s=%d", melodycli.InstanceIndexFlagName, index),
                )
            }

            /* after the instance flags, as the in-process runner hands the child */
            arguments = append(arguments, config.Arguments...)

            entry.Binary = binary
            entry.Arguments = arguments
        }

        entries = append(entries, entry)
    }

    return entries, nil
}

/* Command replaces only the binary and the command name; Arguments follow it */
func commandLineOf(config *EntryConfig) []string {
    if 0 == len(config.Command) {
        return config.Command
    }

    return append(append(make([]string, 0, len(config.Command)+len(config.Arguments)), config.Command...), config.Arguments...)
}

func resolveEntryLogPath(
    commandName string,
    config *EntryConfig,
    logsDirectory string,
    instances int,
    index int,
    requiresLogPath bool,
    logDirectoryOwner string,
    directoryMode os.FileMode,
) (logPath string, unownedDirectory string, err error) {
    logPath, unownedDirectory, _, err = resolveEntryLogPathHandingOver(commandName, config, logsDirectory, instances, index, requiresLogPath, logDirectoryOwner, directoryMode)

    return logPath, unownedDirectory, err
}

/* resolveEntryLogPathHandingOver also answers the directories it created and handed to the entry's user */
func resolveEntryLogPathHandingOver(
    commandName string,
    config *EntryConfig,
    logsDirectory string,
    instances int,
    index int,
    requiresLogPath bool,
    logDirectoryOwner string,
    directoryMode os.FileMode,
) (logPath string, unownedDirectory string, handed []string, err error) {
    joined, joinErr := entryLogPath(commandName, config, logsDirectory, instances, index, requiresLogPath)
    if nil != joinErr || "" == joined {
        return "", "", nil, joinErr
    }

    cleanedLogsDirectory := filepath.Clean(logsDirectory)

    /* under system cron the shell aborts the command when >> cannot create its file */
    handOff := &logDirectoryHandOff{commandName: commandName, owner: logDirectoryOwner}

    if mkdirErr := makeDirectoriesBelow(cleanedLogsDirectory, filepath.Dir(joined), directoryMode, handOff.hand, handOff.judge); nil != mkdirErr {
        /* a refusal of the hand-off names the entry's user already */
        var handOffErr *exception.Error
        if true == errors.As(mkdirErr, &handOffErr) {
            return "", "", nil, mkdirErr
        }

        return "", "", nil, exception.NewError(
            "cron: could not create the log file directory",
            exceptioncontract.Context{
                "command":   commandName,
                "directory": filepath.Dir(joined),
            },
            mkdirErr,
        )
    }

    return joined, handOff.unownedDirectory, handOff.handed, nil
}

/* "" for an entry that writes no log */
func entryLogPath(
    commandName string,
    config *EntryConfig,
    logsDirectory string,
    instances int,
    index int,
    requiresLogPath bool,
) (string, error) {
    if true == config.LogDisabled {
        return "", nil
    }

    /* a template without log redirection (k8s) needs no log path */
    if false == requiresLogPath {
        return "", nil
    }

    if "" == logsDirectory {
        return "", exception.NewError(
            "cron: command wants log redirection but no logs directory is configured; set --logs-directory, set the MELODY_CRON_LOGS_DIRECTORY key, or set EntryConfig.LogDisabled=true",
            exceptioncontract.Context{
                "command":   commandName,
                "flag":      LogsDirectoryFlagName,
                "parameter": ParameterLogsDirectory,
            },
            ErrNoLogsDirectory,
        )
    }

    logFileName := config.LogFileName
    if "" == logFileName {
        if true == config.LogFileNameRaw {
            logFileName = rawLogFileName(commandName) + ".log"
        } else {
            logFileName = sanitizeLogFileName(commandName) + ".log"
        }
    }

    if 1 < instances {
        /* cut from the file's own name, so a dotted subdirectory stays whole */
        base, extension := splitLogFileExtension(filepath.Base(logFileName))
        logFileName = filepath.Join(filepath.Dir(logFileName), fmt.Sprintf("%s-%d%s", base, index, extension))
    }

    joined := filepath.Join(logsDirectory, logFileName)
    cleanedLogsDirectory := filepath.Clean(logsDirectory)

    /* the logs directory itself is no file the entry can append to */
    if false == isWithinDirectory(joined, cleanedLogsDirectory) || joined == cleanedLogsDirectory {
        return "", exception.NewError(
            "cron: EntryConfig.LogFileName resolves to a path that escapes the logs directory or is the logs directory itself; use a file name that stays within the logs directory",
            exceptioncontract.Context{
                "command":       commandName,
                "logFileName":   config.LogFileName,
                "resolvedPath":  joined,
                "logsDirectory": cleanedLogsDirectory,
            },
            ErrDestinationEscape,
        )
    }

    return joined, nil
}
