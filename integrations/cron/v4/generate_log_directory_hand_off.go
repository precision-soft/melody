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

/* logDirectoryOwnership is what a run knows of the owners of the log directories it creates: whether its template runs every entry as a user, and the directories it left root's for a user the host does not know */
type logDirectoryOwnership struct {
    rendersUserColumn bool
    unowned           []unownedLogDirectory
    /* handedTo names the user each directory this run handed over belongs to, so a later entry of another user is refused before its >> fails every tick */
    handedTo map[string]handedLogDirectory
}

type handedLogDirectory struct {
    user    string
    command string
}

/* refuseAnotherUsersDirectory answers an entry whose log file sits in a directory this run handed to another user's entry, which the entry's user cannot write */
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

/* a user the generating host does not know is the ordinary build-host case: the directories stay root's and the run warns */
type logDirectoryHandOff struct {
    commandName      string
    owner            string
    resolved         bool
    hands            bool
    userId           int
    groupId          int
    unownedDirectory string
    handed           []string
}

func (instance *logDirectoryHandOff) hand(directory string, descriptor int) error {
    if false == instance.resolved {
        instance.resolved = true

        if "" == instance.owner || 0 != logDirectoryEffectiveUserId() {
            return nil
        }

        ownerAccount, lookupErr := logDirectoryLookupUser(instance.owner)
        if nil != lookupErr {
            instance.unownedDirectory = directory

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

        instance.hands, instance.userId, instance.groupId = true, userId, groupId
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
