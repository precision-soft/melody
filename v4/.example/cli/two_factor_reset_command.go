package cli

import (
    "fmt"
    "os"
    "os/user"
    "strings"

    examplejournal "github.com/precision-soft/melody/v4/.example/journal"
    "github.com/precision-soft/melody/v4/.example/service"
    "github.com/precision-soft/melody/v4/.example/twofactor"
    melodyclicontract "github.com/precision-soft/melody/v4/cli/contract"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodylogging "github.com/precision-soft/melody/v4/logging"
    melodyloggingcontract "github.com/precision-soft/melody/v4/logging/contract"
)

const (
    TwoFactorResetCommandName = "example:twofactor:reset"

    /* TwoFactorResetActorPrefix marks an audit actor as the account of the system user who ran the command */
    TwoFactorResetActorPrefix = "operator:"
)

/* TwoFactorRemovalAudit writes the audit entry of a removed second factor inside the removal's transaction. */
type TwoFactorRemovalAudit func(transactionRuntime melodycontainercontract.Runtime, actor string, userId string) error

type TwoFactorResetCommand struct {
    userService *melodycontainer.LazyService[*service.UserService]
    storeSource twofactor.StoreSource
    audit       TwoFactorRemovalAudit
}

func NewTwoFactorResetCommand(userService *melodycontainer.LazyService[*service.UserService], storeSource twofactor.StoreSource, audit TwoFactorRemovalAudit) *TwoFactorResetCommand {
    return &TwoFactorResetCommand{userService: userService, storeSource: storeSource, audit: audit}
}

func (instance *TwoFactorResetCommand) Name() string {
    return TwoFactorResetCommandName
}

func (instance *TwoFactorResetCommand) Description() string {
    return "removes the second factor of the user named as the argument, for an account whose authenticator and recovery codes are both lost"
}

func (instance *TwoFactorResetCommand) Flags() []melodyclicontract.Flag {
    return []melodyclicontract.Flag{}
}

func (instance *TwoFactorResetCommand) Run(runtimeInstance melodycontainercontract.Runtime, commandContext *melodyclicontract.CommandContext) error {
    writer := commandContext.Writer

    arguments := commandContext.Args().Slice()
    if 1 != len(arguments) {
        return fmt.Errorf("name exactly one user whose second factor to remove, as the argument (got %d)", len(arguments))
    }

    username := strings.TrimSpace(arguments[0])

    if refuseErr := refuseWithoutCatalogueDatabase(runtimeInstance, instance.Name(), "the removal"); nil != refuseErr {
        return refuseErr
    }

    userService, resolveErr := instance.userService.Resolve(runtimeInstance)
    if nil != resolveErr {
        return resolveErr
    }

    account, known, findErr := userService.FindByUsernameInDirectory(runtimeInstance, username)
    if nil != findErr {
        return findErr
    }

    if false == known {
        return fmt.Errorf("user %q does not exist", username)
    }

    store, storeErr := instance.storeSource(runtimeInstance)
    if nil != storeErr {
        return storeErr
    }

    actor := twoFactorResetActor(runtimeInstance)

    removed, deleteErr := store.DeleteEnrollment(runtimeInstance, account.Id, func(transactionRuntime melodycontainercontract.Runtime) error {
        return instance.audit(transactionRuntime, actor, account.Id)
    })
    if nil != deleteErr {
        return deleteErr
    }

    if false == removed {
        _, _ = fmt.Fprintf(writer, "user %q holds no second factor and no pending set-up; nothing to do\n", username)

        return nil
    }

    examplejournal.LoggerOr(runtimeInstance, melodylogging.EmergencyLogger()).Warning(
        "the second factor of an account was removed from the console",
        melodyloggingcontract.Context{"userId": account.Id, "username": username, "actor": actor, "command": TwoFactorResetCommandName},
    )

    _, _ = fmt.Fprintf(writer, "removed the second factor of user %q; the account signs in with its password and enrolls again\n", username)

    return nil
}

/* twoFactorResetActor names the system account that ran the command, the console run when none is known */
func twoFactorResetActor(runtimeInstance melodycontainercontract.Runtime) string {
    if current, currentErr := user.Current(); nil == currentErr && "" != strings.TrimSpace(current.Username) {
        return TwoFactorResetActorPrefix + strings.TrimSpace(current.Username)
    }

    if name := strings.TrimSpace(os.Getenv("USER")); "" != name {
        return TwoFactorResetActorPrefix + name
    }

    return service.ActorFromRuntime(runtimeInstance)
}

var _ melodyclicontract.Command = (*TwoFactorResetCommand)(nil)
