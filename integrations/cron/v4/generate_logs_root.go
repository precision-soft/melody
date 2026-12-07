package cron

import (
    "errors"
    "os"
    "os/user"
    "path/filepath"
    "slices"
    "sort"
    "strings"

    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

/* createTheLogsRoot creates the logs directory before anything is rendered, since under system cron a shell whose redirection cannot create its file aborts the command, once the entries are known: a generator running as root refuses, before creating anything, a root its entries' users could not use, since the root it would create is root's and nothing hands it over. Only a template that runs every entry as a user is judged, and GeneratorConfig.LogsDirectoryCheckDisabled skips the judgement. */
func createTheLogsRoot(scheduledCommands []*ScheduledCommand, options *runOptions, requiresLogPath bool) error {
    root := options.logsDirectory
    if "" == root || false == requiresLogPath {
        return nil
    }

    if false == options.logsDirectoryCheckOff && 0 == logDirectoryEffectiveUserId() && true == requiresLogPath && true == options.logDirectoryOwnership.rendersUserColumn {
        if refusalErr := judgeTheLogsRoot(root, logsRootWriters(root, scheduledCommands, options, requiresLogPath), options.directoryMode&^logDirectoryUmask()); nil != refusalErr {
            return refusalErr
        }
    }

    /* creating it is idempotent, so a run that fails later leaves it behind */
    if mkdirErr := os.MkdirAll(root, options.directoryMode); nil != mkdirErr {
        return exception.NewError(
            "cron: could not create the logs directory",
            exceptioncontract.Context{"directory": root},
            mkdirErr,
        )
    }

    return nil
}

/* logsRootWriter is one user's use of the logs root: the files it writes directly in it, whether one of its entries logs in a subdirectory, which needs search on the root, and the commands behind both */
type logsRootWriter struct {
    user          string
    directFiles   []string
    throughRoot   bool
    commands      []string
}

/* logsRootWriters answers, sorted by user, the users other than root an entry runs as and what they need of the root; the heartbeat, a file the default user touches, counts as a direct writer when it sits in the root; an entry the expansion will refuse is left to that refusal */
func logsRootWriters(root string, scheduledCommands []*ScheduledCommand, options *runOptions, requiresLogPath bool) []logsRootWriter {
    cleanedRoot := filepath.Clean(root)
    byUser := map[string]*logsRootWriter{}

    record := func(entryUser string, commandName string, path string) {
        if "" == entryUser || "root" == entryUser || false == isWithinDirectory(path, cleanedRoot) {
            return
        }

        writer, known := byUser[entryUser]
        if false == known {
            writer = &logsRootWriter{user: entryUser}
            byUser[entryUser] = writer
        }

        if cleanedRoot == filepath.Dir(path) {
            writer.directFiles = append(writer.directFiles, path)
        } else {
            writer.throughRoot = true
        }

        if false == slices.Contains(writer.commands, commandName) {
            writer.commands = append(writer.commands, commandName)
        }
    }

    for _, scheduled := range scheduledCommands {
        config := scheduled.Config

        entryUser := config.User
        if "" == entryUser {
            entryUser = options.defaultUserName
        }

        instances, instancesErr := resolveEntryInstances(scheduled.CommandName, config.Instances)
        if nil != instancesErr {
            continue
        }

        for index := 1; index <= instances; index++ {
            logPath, logPathErr := entryLogPath(scheduled.CommandName, &config, root, instances, index, requiresLogPath)
            if nil == logPathErr && "" != logPath {
                record(entryUser, scheduled.CommandName, logPath)
            }
        }
    }

    if true == options.heartbeatEnabled && "" != options.heartbeatPath {
        record(options.defaultUserName, "heartbeat", options.heartbeatPath)
    }

    writers := make([]logsRootWriter, 0, len(byUser))
    for _, writer := range byUser {
        sort.Strings(writer.commands)
        writers = append(writers, *writer)
    }
    sort.Slice(writers, func(left int, right int) bool { return writers[left].user < writers[right].user })

    return writers
}

/* the doors judgeTheLogsRoot reads the directory, a user's groups and an access control list through, so a pin drives it without running as root */
var (
    logDirectoryStat                 = os.Stat
    logDirectoryGroupIds             = func(account *user.User) ([]string, error) { return account.GroupIds() }
    logDirectoryHasAccessControlList = hasAccessControlList
    logDirectoryUmask                = processUmask
)

const (
    accessWrite  = 0o2
    accessSearch = 0o1
)

/* judgeTheLogsRoot refuses a root a user an entry runs as could not use: a missing one, which root would create as its own under createMode, for a user that writes a file directly in it or that logs in a subdirectory and could not enter it; an existing one that user cannot write and enter, or, for a user logging in a subdirectory, cannot enter. A user the host does not know, uid 0 under any name, a user whose groups cannot be read and a directory carrying an access control list are not judged, since its mode bits do not tell; a direct writer whose log file exists already is judged on that file. */
func judgeTheLogsRoot(root string, writers []logsRootWriter, createMode os.FileMode) error {
    known := make([]logsRootWriter, 0, len(writers))
    accounts := map[string]*user.User{}
    for _, writer := range writers {
        account, lookupErr := logDirectoryLookupUser(writer.user)
        if nil != lookupErr || "0" == account.Uid {
            continue
        }

        accounts[writer.user] = account
        known = append(known, writer)
    }

    if 0 == len(known) {
        return nil
    }

    information, statErr := logDirectoryStat(root)
    if nil != statErr {
        if false == errors.Is(statErr, os.ErrNotExist) {
            return exception.NewError("cron: could not read the logs directory "+root, exceptioncontract.Context{"directory": root}, statErr)
        }

        missingUsers, missingCommands := make([]string, 0), make([]string, 0)
        unenterableUsers, unenterableCommands := make([]string, 0), make([]string, 0)
        for _, writer := range known {
            if 0 < len(writer.directFiles) {
                missingUsers = append(missingUsers, writer.user)
                missingCommands = append(missingCommands, writer.commands...)

                continue
            }

            if false == writer.throughRoot {
                continue
            }

            groups, groupsKnown := accountGroups(accounts[writer.user])
            if true == groupsKnown && false == holdsAccess(createMode, "0", "0", accounts[writer.user], groups, accessSearch) {
                unenterableUsers = append(unenterableUsers, writer.user)
                unenterableCommands = append(unenterableCommands, writer.commands...)
            }
        }

        if 0 == len(missingUsers) {
            if 0 == len(unenterableUsers) {
                return nil
            }

            return logsRootRefusal("cron: the logs directory "+root+" does not exist, and created by a generator running as root it would be root's with the mode "+createMode.String()+", which "+strings.Join(unenterableUsers, ", ")+" could not enter to reach their log subdirectories; create it beforehand with an owner or a mode they can enter, or set GeneratorConfig.DirectoryMode to a mode granting others search", root, unenterableUsers, unenterableCommands, createMode.String())
        }

        return logsRootRefusal("cron: the logs directory "+root+" does not exist, and created by a generator running as root it would be root's, where "+strings.Join(missingUsers, ", ")+" write their log files directly; create it beforehand with an owner or a mode they can write, or give those entries log file names in directories of their own", root, missingUsers, missingCommands, "")
    }

    if false == information.IsDir() {
        return exception.NewError("cron: the logs directory "+root+" is not a directory", exceptioncontract.Context{"directory": root}, ErrLogsDirectoryNotWritable)
    }

    ownerUserId, ownerGroupId, ownerKnown := directoryOwner(information)
    if false == ownerKnown || true == logDirectoryHasAccessControlList(root) {
        return nil
    }

    blockedUsers, blockedCommands := make([]string, 0), make([]string, 0)
    for _, writer := range known {
        groups, groupsKnown := accountGroups(accounts[writer.user])
        if false == groupsKnown {
            continue
        }

        /* a log file is reached through the root, so every writer needs search on it, and a direct writer whose file is not there and its own needs write too */
        needed := os.FileMode(accessSearch)
        if 0 < len(writer.directFiles) && false == directFilesWritable(writer.directFiles, accounts[writer.user], groups) {
            needed = accessWrite | accessSearch
        }

        if false == holdsAccess(information.Mode().Perm(), ownerUserId, ownerGroupId, accounts[writer.user], groups, needed) {
            blockedUsers = append(blockedUsers, writer.user)
            blockedCommands = append(blockedCommands, writer.commands...)
        }
    }

    if 0 == len(blockedUsers) {
        return nil
    }

    return logsRootRefusal("cron: the logs directory "+root+" ("+information.Mode().Perm().String()+") cannot be used by "+strings.Join(blockedUsers, ", ")+", who write their log files in it; give it an owner or a mode they can write and enter, or give those entries log file names in directories of their own", root, blockedUsers, blockedCommands, information.Mode().Perm().String())
}

func logsRootRefusal(message string, root string, users []string, commands []string, mode string) error {
    sort.Strings(commands)
    context := exceptioncontract.Context{"directory": root, "users": users, "commands": slices.Compact(commands)}
    if "" != mode {
        context["mode"] = mode
    }

    return exception.NewError(message, context, ErrLogsDirectoryNotWritable)
}

/* accountGroups answers the account's primary group and its supplementary ones, false when they cannot be read */
func accountGroups(account *user.User) ([]string, bool) {
    extraGroups, groupsErr := logDirectoryGroupIds(account)
    if nil != groupsErr {
        return nil, false
    }

    return append([]string{account.Gid}, extraGroups...), true
}

/* directFilesWritable answers whether every log file the user writes directly in the root exists already and can be appended to by it: the redirection then needs only search on the directory */
func directFilesWritable(paths []string, account *user.User, groups []string) bool {
    for _, path := range paths {
        information, statErr := logDirectoryStat(path)
        if nil != statErr || false == information.Mode().IsRegular() {
            return false
        }

        ownerUserId, ownerGroupId, ownerKnown := directoryOwner(information)
        if false == ownerKnown || false == holdsAccess(information.Mode().Perm(), ownerUserId, ownerGroupId, account, groups, accessWrite) {
            return false
        }
    }

    return true
}

/* holdsAccess answers whether the account holds the access bits on a file of the mode and owner, read from the one class it falls in: the owner's, else the owning group's among its groups, else the others' */
func holdsAccess(mode os.FileMode, ownerUserId string, ownerGroupId string, account *user.User, groups []string, needed os.FileMode) bool {
    if account.Uid == ownerUserId {
        return needed == (mode>>6)&needed
    }

    if true == slices.Contains(groups, ownerGroupId) {
        return needed == (mode>>3)&needed
    }

    return needed == mode&needed
}
