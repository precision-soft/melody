package cli

import (
    "context"
    "errors"
    "fmt"
    "io"
    "strings"

    "github.com/precision-soft/melody/v4/.example/entity"
    "github.com/precision-soft/melody/v4/.example/persistence"
    "github.com/precision-soft/melody/v4/.example/repository"
    "github.com/precision-soft/melody/v4/.example/security"
    "github.com/precision-soft/melody/v4/.example/service"
    "github.com/precision-soft/melody/v4/.example/validation"
    melodyclicontract "github.com/precision-soft/melody/v4/cli/contract"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
)

/* UserCreateCommand creates an account from the console: the door the first administrator of a deployment comes through, since outside development the directory starts empty. The username is its one argument, the role its required --role flag, spelt as example:grant:role spells it, and the address its required --email flag; the password is read from the first line of its input — standard input in the wiring — and never from an argument, where the shell history and the process list would keep it. The account is written through the user service, so the trail records it and the created event runs its listeners, as the admin create door does. */
type UserCreateCommand struct {
    userService   *melodycontainer.LazyService[*service.UserService]
    passwordInput io.Reader
}

func NewUserCreateCommand(userService *melodycontainer.LazyService[*service.UserService], passwordInput io.Reader) *UserCreateCommand {
    return &UserCreateCommand{userService: userService, passwordInput: passwordInput}
}

func (instance *UserCreateCommand) Name() string {
    return "example:user:create"
}

func (instance *UserCreateCommand) Description() string {
    return "creates the account named as the argument with the --role and the --email it is given; the password is read from standard input, never from an argument"
}

func (instance *UserCreateCommand) Flags() []melodyclicontract.Flag {
    return []melodyclicontract.Flag{
        &melodyclicontract.StringFlag{
            Name:     "role",
            Usage:    "the application role the account holds",
            Required: true,
            Aliases:  []string{"r"},
        },
        &melodyclicontract.StringFlag{
            Name:     "email",
            Usage:    "the account's address, where its welcome mail goes",
            Required: true,
        },
    }
}

func (instance *UserCreateCommand) Run(runtimeInstance melodycontainercontract.Runtime, commandContext *melodyclicontract.CommandContext) error {
    writer := commandContext.Writer

    /* refused before it reads a password */
    if refuseErr := refuseWithoutCatalogueDatabase(runtimeInstance, instance.Name(), "the account"); nil != refuseErr {
        return refuseErr
    }

    arguments := commandContext.Args().Slice()
    if 1 < len(arguments) {
        return errors.New("name only the account as the argument: the password is read from standard input, never from an argument, where the shell history and the process list keep it")
    }

    if 1 != len(arguments) {
        return errors.New("name the account to create as the argument")
    }

    username := strings.TrimSpace(arguments[0])
    if "" == username {
        return errors.New("the username is required")
    }

    if false == service.CacheSafeIdentifier(repository.NormalizedUsername(username)) {
        return errors.New("the username must stay within 255 bytes")
    }

    role := strings.TrimSpace(commandContext.String("role"))
    if true == strings.Contains(role, ",") {
        return fmt.Errorf("role %q must not contain commas", role)
    }

    if false == entity.IsKnownRole(role) {
        return fmt.Errorf("role %q is not one this application knows (%s)", role, strings.Join(entity.KnownRoleList(), ", "))
    }

    email := commandContext.String("email")
    if emailRefusal := validation.EmailAddressRefusal(email); "" != emailRefusal {
        return errors.New(emailRefusal)
    }

    password, readErr := instance.readPassword(runtimeInstance.Context())
    if nil != readErr {
        return readErr
    }

    passwordHash, hashErr := security.HashPassword(password)
    if nil != hashErr {
        return hashErr
    }

    userService, resolveErr := instance.userService.Resolve(runtimeInstance)
    if nil != resolveErr {
        return resolveErr
    }

    user, createErr := userService.Create(runtimeInstance, "", username, email, passwordHash, []string{role})
    if nil != createErr {
        if true == errors.Is(createErr, repository.ErrUsernameAlreadyExists) {
            return fmt.Errorf("user %q already exists", username)
        }

        if true == errors.Is(createErr, repository.ErrEmailAlreadyExists) {
            return fmt.Errorf("the address %q already belongs to an account", email)
        }

        return createErr
    }

    _, _ = fmt.Fprintf(writer, "created user %q (%s) holding role %q\n", user.Username, user.Id, role)

    if true == cacheIsProcessLocal(runtimeInstance) {
        _, _ = fmt.Fprintln(writer, processLocalCacheNotice)
    }

    return nil
}

/* readPassword reads the first line of the command's input, trimmed as the admin create door trims a password, and refuses an empty one or one past what bcrypt reads */
func (instance *UserCreateCommand) readPassword(ctx context.Context) (string, error) {
    if nil == instance.passwordInput {
        return "", errors.New("the password is read from standard input, and this command has none")
    }

    password, readErr := readFirstLine(ctx, instance.passwordInput, security.PasswordMaximumBytes, "password: ")
    if true == errors.Is(readErr, errFirstLineTooLong) {
        return "", errors.New(security.PasswordTooLongMessage)
    }

    if nil != readErr {
        return "", fmt.Errorf("reading the password from standard input: %w", readErr)
    }

    if "" == password {
        return "", errors.New("the password is required, as the first line of standard input")
    }

    if security.PasswordMinimumBytes > len(password) {
        return "", errors.New(security.PasswordTooShortMessage)
    }

    return password, nil
}

var _ melodyclicontract.Command = (*UserCreateCommand)(nil)

/* without the catalogue database the directory and the catalogue are the memory of each process: a write from a console process would live in it alone and end with it, the server never seeing it, so a command that writes refuses rather than report a success nobody keeps */
func refuseWithoutCatalogueDatabase(runtimeInstance melodycontainercontract.Runtime, commandName string, written string) error {
    storage, storageErr := melodyruntime.FromRuntime[*persistence.CatalogStorage](runtimeInstance, persistence.ServiceCatalogStorage)
    if nil != storageErr {
        return storageErr
    }

    if false == storage.IsPersistent() {
        return fmt.Errorf("%s needs the catalogue database (MYSQL_*): without one the directory and the catalogue are each process's own memory, and %s would end with this command instead of reaching the server", commandName, written)
    }

    return nil
}
