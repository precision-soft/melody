package cli

import (
    "fmt"
    "strings"

    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/repository"
    "github.com/precision-soft/melody/v4/.example/service"
    melodyclicontract "github.com/precision-soft/melody/v4/cli/contract"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
)

type GrantRoleCommand struct {
    userService *melodycontainer.LazyService[*service.UserService]
}

func NewGrantRoleCommand(userService *melodycontainer.LazyService[*service.UserService]) *GrantRoleCommand {
    return &GrantRoleCommand{userService: userService}
}

func (instance *GrantRoleCommand) Name() string {
    return "example:grant:role"
}

func (instance *GrantRoleCommand) Description() string {
    return "grants an application role to the user named as the argument (demonstrates a required command-owned --role flag and a lazily-resolved service)"
}

func (instance *GrantRoleCommand) Flags() []melodyclicontract.Flag {
    return []melodyclicontract.Flag{
        &melodyclicontract.StringFlag{
            Name:     "role",
            Usage:    "the application role to grant (this is the command's own flag, not the runtime process role)",
            Required: true,
            Aliases:  []string{"r"},
        },
    }
}

func (instance *GrantRoleCommand) Run(runtimeInstance melodycontainercontract.Runtime, commandContext *melodyclicontract.CommandContext) error {
    writer := commandContext.Writer

    /* the voter compares exactly, so an untrimmed or unknown role would be stored and grant nothing */
    role := strings.TrimSpace(commandContext.String("role"))

    arguments := commandContext.Args().Slice()
    if 1 != len(arguments) {
        return fmt.Errorf("name exactly one user to grant the role to, as the argument (got %d)", len(arguments))
    }

    user := arguments[0]

    if true == strings.Contains(role, ",") {
        /* the roles column is comma-joined, so a comma would split the role on the next read */
        return fmt.Errorf("role %q must not contain commas", role)
    }

    if false == entity.IsKnownRole(role) {
        return fmt.Errorf("role %q is not one this application knows (%s)", role, strings.Join(entity.KnownRoleList(), ", "))
    }

    userService, resolveErr := instance.userService.Resolve(runtimeInstance)
    if nil != resolveErr {
        return resolveErr
    }

    account, known, findErr := userService.FindByUsernameInDirectory(runtimeInstance, user)
    if nil != findErr {
        return findErr
    }

    _, _ = fmt.Fprintf(writer, "user service resolved lazily: user %q known=%t\n", user, known)

    if false == known {
        return fmt.Errorf("user %q does not exist", user)
    }

    /* the repository decides whether the role is held, because the read above may come from a cache */
    granted, outcome, grantErr := userService.GrantRole(runtimeInstance, account.Id, role)
    if nil != grantErr {
        /* the write committed: a refusing listener is reported, not answered as a failed grant */
        if nil != granted && repository.GrantRoleGranted == outcome {
            _, _ = fmt.Fprintf(writer, "granted role %q to user %q, but the listeners that drop the account's cache entries were not told: %v\n", role, user, grantErr)

            return fmt.Errorf("the role was granted, and the cache entries of user %q could not be dropped: %w", user, grantErr)
        }

        return grantErr
    }

    switch outcome {
    case repository.GrantRoleAccountAbsent:
        return fmt.Errorf("user %q disappeared before the role could be granted", user)
    case repository.GrantRoleAlreadyHeld:
        _, _ = fmt.Fprintf(writer, "user %q already holds role %q; nothing to do\n", user, role)

        return nil
    }

    _, _ = fmt.Fprintf(writer, "granted role %q to user %q\n", role, user)

    if true == cacheIsProcessLocal(runtimeInstance) {
        _, _ = fmt.Fprintln(writer, processLocalCacheNotice)
    }

    return nil
}

var _ melodyclicontract.Command = (*GrantRoleCommand)(nil)
