package cron

import (
    "errors"
    "fmt"
    "os"
    "os/user"
    "path/filepath"
    "strings"
    "testing"

    clicontract "github.com/precision-soft/melody/v4/cli/contract"
)

func TestResolveEntryLogPath_TheSubdirectoriesCreatedForAnEntryAreHandedToItsUserWhenRunningAsRoot(t *testing.T) {
    logsDirectory := t.TempDir()
    chowned := withLogDirectoryOwnership(t, 0, func(name string) (*user.User, error) {
        return &user.User{Username: name, Uid: "1234", Gid: "5678"}, nil
    })

    if _, _, resolveErr := resolveEntryLogPath("reports:daily", &EntryConfig{LogFileName: "a/b/app.log"}, logsDirectory, 1, 1, true, "deploy", DefaultGeneratorDirectoryMode); nil != resolveErr {
        t.Fatalf("resolve: %v", resolveErr)
    }

    expected := []string{filepath.Join(logsDirectory, "a") + " 1234:5678", filepath.Join(logsDirectory, "a", "b") + " 1234:5678"}
    if fmt.Sprint(expected) != fmt.Sprint(*chowned) {
        t.Fatalf("expected the created directories handed to the entry's user, got %v", *chowned)
    }
}

func TestResolveEntryLogPath_ALinkPlantedInAnExistingParentIsNeverFollowed(t *testing.T) {
    chowned := withLogDirectoryOwnership(t, 0, func(name string) (*user.User, error) {
        return &user.User{Username: name, Uid: "1234", Gid: "5678"}, nil
    })

    logsDirectory := t.TempDir()
    target := t.TempDir()

    if mkdirErr := os.Mkdir(filepath.Join(logsDirectory, "a"), 0o755); nil != mkdirErr {
        t.Fatalf("mkdir: %v", mkdirErr)
    }

    if symlinkErr := os.Symlink(target, filepath.Join(logsDirectory, "a", "b")); nil != symlinkErr {
        t.Fatalf("symlink: %v", symlinkErr)
    }

    for _, logFileName := range []string{"a/b/app.log", "a/b/c/app.log"} {
        _, _, resolveErr := resolveEntryLogPath("reports:daily", &EntryConfig{LogFileName: logFileName}, logsDirectory, 1, 1, true, "deploy", DefaultGeneratorDirectoryMode)
        if false == errors.Is(resolveErr, ErrLogDirectoryReplaced) {
            t.Fatalf("%s: expected the planted link refused, got %v", logFileName, resolveErr)
        }
    }

    if entries, _ := os.ReadDir(target); 0 != len(entries) || 0 != len(*chowned) {
        t.Fatalf("expected nothing created behind the link nor handed away, got %d entries and %v", len(entries), *chowned)
    }
}

func TestResolveEntryLogPath_AnEntryUserTheHostDoesNotKnowLeavesTheDirectoryRootsAndAnswersIt(t *testing.T) {
    logsDirectory := t.TempDir()
    chowned := withLogDirectoryOwnership(t, 0, func(name string) (*user.User, error) {
        return nil, user.UnknownUserError(name)
    })

    resolved, unownedDirectory, resolveErr := resolveEntryLogPath("reports:daily", &EntryConfig{LogFileName: "a/b/app.log"}, logsDirectory, 1, 1, true, "ghost", DefaultGeneratorDirectoryMode)
    if nil != resolveErr {
        t.Fatalf("expected the generation to continue over a user the host does not know, got %v", resolveErr)
    }

    if filepath.Join(logsDirectory, "a", "b", "app.log") != resolved || filepath.Join(logsDirectory, "a") != unownedDirectory || 0 != len(*chowned) {
        t.Fatalf("expected the shallowest created directory answered and nothing handed away, got %q %q %v", resolved, unownedDirectory, *chowned)
    }
}

func TestResolveEntryLogPath_NothingIsHandedAwayWhenNotRootOrWithoutAUserOrWhenNothingWasCreated(t *testing.T) {
    logsDirectory := t.TempDir()
    chowned := withLogDirectoryOwnership(t, 1000, func(name string) (*user.User, error) {
        return &user.User{Username: name, Uid: fmt.Sprint(os.Getuid()), Gid: "5678"}, nil
    })

    if _, _, resolveErr := resolveEntryLogPath("reports:daily", &EntryConfig{LogFileName: "a/app.log"}, logsDirectory, 1, 1, true, "deploy", DefaultGeneratorDirectoryMode); nil != resolveErr {
        t.Fatalf("resolve: %v", resolveErr)
    }

    logDirectoryEffectiveUserId = func() int { return 0 }

    if _, _, resolveErr := resolveEntryLogPath("reports:daily", &EntryConfig{LogFileName: "b/app.log"}, logsDirectory, 1, 1, true, "", DefaultGeneratorDirectoryMode); nil != resolveErr {
        t.Fatalf("resolve: %v", resolveErr)
    }

    if _, _, resolveErr := resolveEntryLogPath("reports:daily", &EntryConfig{LogFileName: "a/app.log"}, logsDirectory, 1, 1, true, "deploy", DefaultGeneratorDirectoryMode); nil != resolveErr {
        t.Fatalf("resolve: %v", resolveErr)
    }

    if 0 != len(*chowned) {
        t.Fatalf("expected nothing handed away, got %v", *chowned)
    }
}

func TestRunWarnsOfALogDirectoryLeftRootsForAUserTheHostDoesNotKnow(t *testing.T) {
    withLogDirectoryOwnership(t, 0, func(name string) (*user.User, error) {
        return nil, user.UnknownUserError(name)
    })

    tempDir := t.TempDir()

    stdout, runErr := runGenerateCommand(
        t,
        []clicontract.Command{
            newFakeCommandWithConfig("reports:daily", EntryConfig{Schedule: &Schedule{Minute: "0", Hour: "3"}, LogFileName: "reports/daily.log"}),
        },
        []string{
            "--out", filepath.Join(tempDir, "crontab"),
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "ghost",
        },
    )
    if nil != runErr {
        t.Fatalf("expected the generation to continue, got %v", runErr)
    }

    if false == strings.Contains(stdout, "stays owned by root") || false == strings.Contains(stdout, filepath.Join(tempDir, "logs", "reports")) {
        t.Fatalf("expected the warning naming the directory, got %q", stdout)
    }
}

func TestResolveEntryLogPath_AnOwnerWithANonNumericIdIsRefusedNamingTheDirectory(t *testing.T) {
    withLogDirectoryOwnership(t, 0, func(name string) (*user.User, error) {
        return &user.User{Username: name, Uid: "S-1-5-21", Gid: "5678"}, nil
    })

    logsDirectory := t.TempDir()

    _, _, resolveErr := resolveEntryLogPath("reports:daily", &EntryConfig{LogFileName: "a/app.log"}, logsDirectory, 1, 1, true, "deploy", DefaultGeneratorDirectoryMode)
    if nil == resolveErr || false == strings.Contains(resolveErr.Error(), "ids are not numeric") {
        t.Fatalf("expected a non-numeric owner id refused, got %v", resolveErr)
    }
}

func TestResolveEntryLogPath_AFailedHandOverIsAnsweredNamingTheDirectory(t *testing.T) {
    withLogDirectoryOwnership(t, 0, func(name string) (*user.User, error) {
        return &user.User{Username: name, Uid: "1234", Gid: "5678"}, nil
    })

    refused := errors.New("operation not permitted")
    logDirectoryChown = func(name string, descriptor int, userId int, groupId int) error {
        return refused
    }

    logsDirectory := t.TempDir()

    _, _, resolveErr := resolveEntryLogPath("reports:daily", &EntryConfig{LogFileName: "a/app.log"}, logsDirectory, 1, 1, true, "deploy", DefaultGeneratorDirectoryMode)
    if nil == resolveErr || false == strings.Contains(resolveErr.Error(), "could not hand the log directory") || false == errors.Is(resolveErr, refused) {
        t.Fatalf("expected the failed hand-over answered with its cause, got %v", resolveErr)
    }
}

func TestExpandEntriesForCommand_AnotherUsersEntryInADirectoryHandedToTheFirstIsRefused(t *testing.T) {
    withLogDirectoryOwnership(t, 0, func(name string) (*user.User, error) {
        return &user.User{Username: name, Uid: fmt.Sprint(os.Getuid()), Gid: "5678"}, nil
    })

    logsDirectory := t.TempDir()
    ownership := &logDirectoryOwnership{rendersUserColumn: true}
    schedule := &Schedule{Minute: "0", Hour: "3"}

    if _, firstErr := expandEntriesForCommand("reports:daily", &EntryConfig{Schedule: schedule, User: "deploy", LogFileName: "shared/daily.log"}, "/usr/local/bin/app", "root", logsDirectory, true, ownership, DefaultGeneratorDirectoryMode); nil != firstErr {
        t.Fatalf("first entry: %v", firstErr)
    }

    if _, sameUserErr := expandEntriesForCommand("reports:weekly", &EntryConfig{Schedule: schedule, User: "deploy", LogFileName: "shared/weekly.log"}, "/usr/local/bin/app", "root", logsDirectory, true, ownership, DefaultGeneratorDirectoryMode); nil != sameUserErr {
        t.Fatalf("expected the same user's entry admitted, got %v", sameUserErr)
    }

    _, otherUserErr := expandEntriesForCommand("mail:digest", &EntryConfig{Schedule: schedule, User: "www-data", LogFileName: "shared/digest.log"}, "/usr/local/bin/app", "root", logsDirectory, true, ownership, DefaultGeneratorDirectoryMode)
    if false == errors.Is(otherUserErr, ErrLogsDirectoryNotWritable) || false == strings.Contains(otherUserErr.Error(), "handed to its user deploy") {
        t.Fatalf("expected another user's entry in the handed directory refused, got %v", otherUserErr)
    }
}

func TestExpandEntriesForCommand_AnotherUsersEntryInADirectoryAnEarlierRunHandedOverIsRefused(t *testing.T) {
    ownerUserId := os.Getuid()
    withLogDirectoryOwnership(t, 0, func(name string) (*user.User, error) {
        if "deploy" == name {
            return &user.User{Username: name, Uid: fmt.Sprint(ownerUserId), Gid: "5678"}, nil
        }

        return &user.User{Username: name, Uid: fmt.Sprint(ownerUserId + 1), Gid: "5678"}, nil
    })

    logsDirectory := t.TempDir()
    schedule := &Schedule{Minute: "0", Hour: "3"}

    if _, firstRunErr := expandEntriesForCommand("reports:daily", &EntryConfig{Schedule: schedule, User: "deploy", LogFileName: "shared/daily.log"}, "/usr/local/bin/app", "root", logsDirectory, true, &logDirectoryOwnership{rendersUserColumn: true}, 0o750); nil != firstRunErr {
        t.Fatalf("first run: %v", firstRunErr)
    }

    if _, sameUserErr := expandEntriesForCommand("reports:daily", &EntryConfig{Schedule: schedule, User: "deploy", LogFileName: "shared/daily.log"}, "/usr/local/bin/app", "root", logsDirectory, true, &logDirectoryOwnership{rendersUserColumn: true}, 0o750); nil != sameUserErr {
        t.Fatalf("expected the owner's entry admitted on the second run, got %v", sameUserErr)
    }

    _, otherUserErr := expandEntriesForCommand("mail:digest", &EntryConfig{Schedule: schedule, User: "www-data", LogFileName: "shared/digest.log"}, "/usr/local/bin/app", "root", logsDirectory, true, &logDirectoryOwnership{rendersUserColumn: true}, 0o750)
    if false == errors.Is(otherUserErr, ErrLogsDirectoryNotWritable) || false == strings.Contains(otherUserErr.Error(), filepath.Join(logsDirectory, "shared")) {
        t.Fatalf("expected another user's entry in the directory an earlier run handed over refused, got %v", otherUserErr)
    }

    if chmodErr := os.Chmod(filepath.Join(logsDirectory, "shared"), 0o1777); nil != chmodErr {
        t.Fatalf("chmod: %v", chmodErr)
    }

    if _, writableErr := expandEntriesForCommand("mail:digest", &EntryConfig{Schedule: schedule, User: "www-data", LogFileName: "shared/digest.log"}, "/usr/local/bin/app", "root", logsDirectory, true, &logDirectoryOwnership{rendersUserColumn: true}, 0o750); nil != writableErr {
        t.Fatalf("expected a directory others may write admitted, got %v", writableErr)
    }
}

func TestExpandEntriesForCommand_AGroupWritableDirectoryAdmitsOnlyAMemberOfItsGroup(t *testing.T) {
    ownerUserId := os.Getuid()
    withLogDirectoryOwnership(t, 0, func(name string) (*user.User, error) {
        if "deploy" == name {
            return &user.User{Username: name, Uid: fmt.Sprint(ownerUserId), Gid: "5678"}, nil
        }

        return &user.User{Username: name, Uid: fmt.Sprint(ownerUserId + 1), Gid: "5678"}, nil
    })

    memberGroups := []string{}
    previousGroups := logDirectoryGroupIds
    t.Cleanup(func() { logDirectoryGroupIds = previousGroups })
    logDirectoryGroupIds = func(*user.User) ([]string, error) { return memberGroups, nil }

    logsDirectory := t.TempDir()
    schedule := &Schedule{Minute: "0", Hour: "3"}

    if _, firstRunErr := expandEntriesForCommand("reports:daily", &EntryConfig{Schedule: schedule, User: "deploy", LogFileName: "shared/daily.log"}, "/usr/local/bin/app", "root", logsDirectory, true, &logDirectoryOwnership{rendersUserColumn: true}, 0o750); nil != firstRunErr {
        t.Fatalf("first run: %v", firstRunErr)
    }

    if chmodErr := os.Chmod(filepath.Join(logsDirectory, "shared"), 0o770); nil != chmodErr {
        t.Fatalf("chmod: %v", chmodErr)
    }

    _, outsiderErr := expandEntriesForCommand("mail:digest", &EntryConfig{Schedule: schedule, User: "www-data", LogFileName: "shared/digest.log"}, "/usr/local/bin/app", "root", logsDirectory, true, &logDirectoryOwnership{rendersUserColumn: true}, 0o750)
    if false == errors.Is(outsiderErr, ErrLogsDirectoryNotWritable) {
        t.Fatalf("expected a user outside the directory's group refused, got %v", outsiderErr)
    }

    memberGroups = []string{fmt.Sprint(os.Getgid())}

    if _, memberErr := expandEntriesForCommand("mail:digest", &EntryConfig{Schedule: schedule, User: "www-data", LogFileName: "shared/digest.log"}, "/usr/local/bin/app", "root", logsDirectory, true, &logDirectoryOwnership{rendersUserColumn: true}, 0o750); nil != memberErr {
        t.Fatalf("expected a member of the directory's group admitted, got %v", memberErr)
    }
}

func TestRunWarnsOfALogDirectoryLeftRootsEvenWhenALaterEntryIsRefused(t *testing.T) {
    withLogDirectoryOwnership(t, 0, func(name string) (*user.User, error) {
        return nil, user.UnknownUserError(name)
    })

    tempDir := t.TempDir()

    stdout, runErr := runGenerateCommand(
        t,
        []clicontract.Command{
            newFakeCommandWithConfig("a:daily", EntryConfig{Schedule: &Schedule{Minute: "0", Hour: "3"}, LogFileName: "reports/daily.log"}),
            newFakeCommandWithConfig("z:refused", EntryConfig{Schedule: &Schedule{Minute: "0", Hour: "4"}, LogFileName: "../outside.log"}),
        },
        []string{
            "--out", filepath.Join(tempDir, "crontab"),
            "--logs-directory", filepath.Join(tempDir, "logs"),
            "--binary", "/usr/local/bin/fakeapp",
            "--user", "ghost",
        },
    )
    if nil == runErr {
        t.Fatal("expected the refused entry to fail the generation")
    }

    if false == strings.Contains(stdout, "stays owned by root") || false == strings.Contains(stdout, filepath.Join(tempDir, "logs", "reports")) {
        t.Fatalf("expected the warning naming the directory beside the refusal, got %q", stdout)
    }
}

func prepareAnotherUsersLogDirectory(t *testing.T) string {
    t.Helper()

    ownerUserId := os.Getuid()
    withLogDirectoryOwnership(t, 0, func(name string) (*user.User, error) {
        if "deploy" == name {
            return &user.User{Username: name, Uid: fmt.Sprint(ownerUserId), Gid: "5678"}, nil
        }

        return &user.User{Username: name, Uid: fmt.Sprint(ownerUserId + 1), Gid: "5678"}, nil
    })

    previousGroups := logDirectoryGroupIds
    t.Cleanup(func() { logDirectoryGroupIds = previousGroups })
    logDirectoryGroupIds = func(*user.User) ([]string, error) { return []string{}, nil }

    logsDirectory := t.TempDir()
    if _, firstRunErr := expandEntriesForCommand("reports:daily", &EntryConfig{Schedule: &Schedule{Minute: "0", Hour: "3"}, User: "deploy", LogFileName: "shared/daily.log"}, "/usr/local/bin/app", "root", logsDirectory, true, &logDirectoryOwnership{rendersUserColumn: true}, 0o750); nil != firstRunErr {
        t.Fatalf("first run: %v", firstRunErr)
    }

    return logsDirectory
}

func TestExpandEntriesForCommand_AnExistingSubdirectoryCarryingAnAccessControlListIsNotJudged(t *testing.T) {
    logsDirectory := prepareAnotherUsersLogDirectory(t)

    previousAccessControlList := logDirectoryHasAccessControlList
    t.Cleanup(func() { logDirectoryHasAccessControlList = previousAccessControlList })
    logDirectoryHasAccessControlList = func(path string) bool { return filepath.Join(logsDirectory, "shared") == path }

    if _, aclErr := expandEntriesForCommand("mail:digest", &EntryConfig{Schedule: &Schedule{Minute: "0", Hour: "3"}, User: "www-data", LogFileName: "shared/digest.log"}, "/usr/local/bin/app", "root", logsDirectory, true, &logDirectoryOwnership{rendersUserColumn: true}, 0o750); nil != aclErr {
        t.Fatalf("expected a subdirectory whose access control list the mode bits do not show admitted, got %v", aclErr)
    }
}

func TestExpandEntriesForCommand_TheLogsDirectoryCheckDoorSkipsTheSubdirectoryJudgement(t *testing.T) {
    logsDirectory := prepareAnotherUsersLogDirectory(t)

    if _, doorErr := expandEntriesForCommand("mail:digest", &EntryConfig{Schedule: &Schedule{Minute: "0", Hour: "3"}, User: "www-data", LogFileName: "shared/digest.log"}, "/usr/local/bin/app", "root", logsDirectory, true, &logDirectoryOwnership{rendersUserColumn: true, judgementDisabled: true}, 0o750); nil != doorErr {
        t.Fatalf("expected LogsDirectoryCheckDisabled to skip the subdirectory judgement, got %v", doorErr)
    }
}

func TestExpandEntriesForCommand_AUserWhoseGroupsCannotBeReadIsJudgedOnTheGroupAndOthersBits(t *testing.T) {
    logsDirectory := prepareAnotherUsersLogDirectory(t)
    logDirectoryGroupIds = func(*user.User) ([]string, error) { return nil, errors.New("groups unreadable") }

    _, closedErr := expandEntriesForCommand("mail:digest", &EntryConfig{Schedule: &Schedule{Minute: "0", Hour: "3"}, User: "www-data", LogFileName: "shared/digest.log"}, "/usr/local/bin/app", "root", logsDirectory, true, &logDirectoryOwnership{rendersUserColumn: true}, 0o750)
    if false == errors.Is(closedErr, ErrLogsDirectoryNotWritable) {
        t.Fatalf("expected a directory neither its group nor others may write refused, got %v", closedErr)
    }

    if chmodErr := os.Chmod(filepath.Join(logsDirectory, "shared"), 0o770); nil != chmodErr {
        t.Fatalf("chmod: %v", chmodErr)
    }

    if _, groupWritableErr := expandEntriesForCommand("mail:digest", &EntryConfig{Schedule: &Schedule{Minute: "0", Hour: "3"}, User: "www-data", LogFileName: "shared/digest.log"}, "/usr/local/bin/app", "root", logsDirectory, true, &logDirectoryOwnership{rendersUserColumn: true}, 0o750); nil != groupWritableErr {
        t.Fatalf("expected a group-writable directory admitted when the groups cannot be read, got %v", groupWritableErr)
    }
}

func TestExpandEntriesForCommand_ASubdirectoryWhoseOwnerCannotBeReadIsRefused(t *testing.T) {
    logsDirectory := prepareAnotherUsersLogDirectory(t)

    previousStatus := logDirectoryStatus
    t.Cleanup(func() { logDirectoryStatus = previousStatus })
    logDirectoryStatus = func(descriptor int) (int, int, uint32, error) { return 0, 0, 0, errors.New("fstat refused") }

    _, statusErr := expandEntriesForCommand("mail:digest", &EntryConfig{Schedule: &Schedule{Minute: "0", Hour: "3"}, User: "www-data", LogFileName: "shared/digest.log"}, "/usr/local/bin/app", "root", logsDirectory, true, &logDirectoryOwnership{rendersUserColumn: true}, 0o750)
    if nil == statusErr || false == strings.Contains(statusErr.Error(), "could not read the owner of the log directory") {
        t.Fatalf("expected the unreadable owner refused naming it, got %v", statusErr)
    }
}
