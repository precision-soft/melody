package cron

import (
    "errors"
    "fmt"
    "os"
    "os/user"
    "path/filepath"
    "strconv"

    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
)

type logDirectoryOwnership struct {
    rendersUserColumn bool
    judgementDisabled bool
    unowned           []unownedLogDirectory
    /* a later entry of another user is refused before its >> fails every tick */
    handedTo map[string]handedLogDirectory
}

type handedLogDirectory struct {
    user    string
    command string
}

/* the entry's user cannot write a directory handed to another user */
func (instance *logDirectoryOwnership) refuseAnotherUsersDirectory(commandName string, owner string, logPath string) error {
    if nil == instance || "" == logPath {
        return nil
    }

    directory := filepath.Dir(logPath)
    handed, known := instance.handedTo[directory]
    if false == known || owner == handed.user {
        return nil
    }

    return exception.NewError(
        "cron: the log directory "+directory+" was created for "+handed.command+" and handed to its user "+handed.user+", who alone can write it, where "+commandName+" writes its log file as "+owner+"; give the entries of different users log file names in directories of their own",
        exceptioncontract.Context{
            "command":   commandName,
            "directory": directory,
            "user":      owner,
            "owner":     handed.user,
        },
        ErrLogsDirectoryNotWritable,
    )
}

func (instance *logDirectoryOwnership) recordHanded(commandName string, owner string, directories []string) {
    if nil == instance || 0 == len(directories) {
        return
    }

    if nil == instance.handedTo {
        instance.handedTo = map[string]handedLogDirectory{}
    }

    for _, directory := range directories {
        instance.handedTo[directory] = handedLogDirectory{user: owner, command: commandName}
    }
}

type unownedLogDirectory struct {
    command   string
    directory string
    user      string
}

func (instance unownedLogDirectory) warningMessage() string {
    return fmt.Sprintf("cron: the log directory %s created for %q stays owned by root: its user %q is not known on this host, so under system cron the entry may not be able to create its log file there; create the directory for that user on the host that runs it", instance.directory, instance.command, instance.user)
}

/* doors so a pin drives the hand-off without running as root */
var (
    logDirectoryEffectiveUserId = os.Geteuid
    logDirectoryLookupUser      = user.Lookup
)

/* the ordinary build-host case: the directories stay root's and the run warns */
type logDirectoryHandOff struct {
    commandName       string
    owner             string
    judgementDisabled bool
    resolved          bool
    unknownOwner      bool
    hands             bool
    userId            int
    groupId           int
    account           *user.User
    unownedDirectory  string
    handed            []string
}

func (instance *logDirectoryHandOff) resolve(directory string) error {
    if true == instance.resolved {
        return nil
    }

    instance.resolved = true

    if "" == instance.owner || 0 != logDirectoryEffectiveUserId() {
        return nil
    }

    ownerAccount, lookupErr := logDirectoryLookupUser(instance.owner)
    if nil != lookupErr {
        instance.unknownOwner = true

        return nil
    }

    userId, userIdErr := strconv.Atoi(ownerAccount.Uid)
    groupId, groupIdErr := strconv.Atoi(ownerAccount.Gid)
    if nil != userIdErr || nil != groupIdErr {
        return exception.NewError(
            "cron: the log directory created for the entry cannot be handed to its user, whose ids are not numeric",
            exceptioncontract.Context{
                "command":   instance.commandName,
                "directory": directory,
                "user":      instance.owner,
            },
            errors.Join(userIdErr, groupIdErr),
        )
    }

    instance.hands, instance.userId, instance.groupId, instance.account = true, userId, groupId, ownerAccount

    return nil
}

func (instance *logDirectoryHandOff) hand(directory string, descriptor int) error {
    if resolveErr := instance.resolve(directory); nil != resolveErr {
        return resolveErr
    }

    if true == instance.unknownOwner && "" == instance.unownedDirectory {
        instance.unownedDirectory = directory
    }

    if false == instance.hands {
        return nil
    }

    if chownErr := logDirectoryChown(directory, descriptor, instance.userId, instance.groupId); nil != chownErr {
        return exception.NewError(
            "cron: could not hand the log directory created for the entry to its user",
            exceptioncontract.Context{
                "command":   instance.commandName,
                "directory": directory,
                "user":      instance.owner,
            },
            chownErr,
        )
    }

    instance.handed = append(instance.handed, directory)

    return nil
}

/* another account owns it and neither its group nor others may write it */
func (instance *logDirectoryHandOff) judge(directory string, descriptor int) error {
    if true == instance.judgementDisabled {
        return nil
    }

    if resolveErr := instance.resolve(directory); nil != resolveErr {
        return resolveErr
    }

    if false == instance.hands {
        return nil
    }

    ownerUserId, ownerGroupId, permission, statusErr := logDirectoryStatus(descriptor)
    if nil != statusErr {
        return exception.NewError(
            "cron: could not read the owner of the log directory",
            exceptioncontract.Context{
                "command":   instance.commandName,
                "directory": directory,
            },
            statusErr,
        )
    }

    if ownerUserId == instance.userId || true == logDirectoryHasAccessControlList(directory) {
        return nil
    }

    /* group write admits only a member; groups that cannot be read are not judged */
    groups, groupsKnown := accountGroups(instance.account)
    if false == groupsKnown {
        if 0 != permission&0o022 {
            return nil
        }
    } else if true == holdsAccess(os.FileMode(permission&0o777), strconv.Itoa(ownerUserId), strconv.Itoa(ownerGroupId), instance.account, groups, accessWrite) {
        return nil
    }

    return exception.NewError(
        "cron: the log directory "+directory+" exists, owned by user id "+strconv.Itoa(ownerUserId)+" and group id "+strconv.Itoa(ownerGroupId)+", with a mode that does not let "+instance.owner+" write it, where "+instance.commandName+" writes its log file as "+instance.owner+"; give the entries of different users log file names in directories of their own, or hand the directory to that user",
        exceptioncontract.Context{
            "command":      instance.commandName,
            "directory":    directory,
            "user":         instance.owner,
            "ownerUserId":  ownerUserId,
            "ownerGroupId": ownerGroupId,
        },
        ErrLogsDirectoryNotWritable,
    )
}
