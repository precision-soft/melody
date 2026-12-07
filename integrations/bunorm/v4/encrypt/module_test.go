package encrypt

import (
    "context"
    "database/sql"
    "database/sql/driver"
    "errors"
    "fmt"
    "io"
    "reflect"
    "sort"
    "strings"
    "testing"

    melodycli "github.com/precision-soft/melody/v4/cli"
    clicontract "github.com/precision-soft/melody/v4/cli/contract"
    clockcontract "github.com/precision-soft/melody/v4/clock/contract"
    melodyconfig "github.com/precision-soft/melody/v4/config"
    configcontract "github.com/precision-soft/melody/v4/config/contract"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    eventcontract "github.com/precision-soft/melody/v4/event/contract"
    "github.com/precision-soft/melody/v4/exception"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    kernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
    "github.com/uptrace/bun"
    "github.com/uptrace/bun/dialect"
    "github.com/uptrace/bun/dialect/mysqldialect"
    "github.com/uptrace/bun/schema"
)

type fakeConnector struct{}

func (instance fakeConnector) Connect(context.Context) (driver.Conn, error) {
    return nil, errors.New("fake connector never connects")
}

func (instance fakeConnector) Driver() driver.Driver {
    return fakeDriver{}
}

type fakeDriver struct{}

func (instance fakeDriver) Open(string) (driver.Conn, error) {
    return nil, errors.New("fake driver never opens")
}

func newMysqlDatabase() *bun.DB {
    return bun.NewDB(sql.OpenDB(fakeConnector{}), mysqldialect.New())
}

type moduleRegistrar struct {
    containercontract.Container
}

func (instance moduleRegistrar) Environment() string {
    return melodyconfig.EnvironmentDevelopment
}

func (instance moduleRegistrar) RegisterService(serviceName string, provider any, options containercontract.RegisterOptions) {
    instance.MustRegister(serviceName, provider, options)
}

func newModuleRegistrar() moduleRegistrar {
    return moduleRegistrar{Container: container.NewContainer(container.ContainerConfig{})}
}

func TestModule_RefusesAConfigWithNoCipherAndNoContexts(t *testing.T) {
    preserveRegistries(t)
    assertPanicsWithMessage(t, "encrypt module needs a cipher or at least one context", func() {
        NewModule(ModuleConfig{}).RegisterServices(newModuleRegistrar())
    })

    assertPanicsWithMessage(t, "encrypt module needs a cipher or at least one context", func() {
        NewModule(ModuleConfig{}).RegisterCliCommands(newFakeKernel())
    })
}

func TestModule_RefusesADatabaseWithoutACipher(t *testing.T) {
    factory := func(runtimeInstance containercontract.Runtime) (*bun.DB, error) {
        return newMysqlDatabase(), nil
    }

    for name, config := range map[string]ModuleConfig{
        "database":                  {Database: newMysqlDatabase()},
        "factory":                   {DatabaseFactory: factory},
        "database beside a context": {Database: newMysqlDatabase(), Contexts: []CommandContextConfig{{Name: "payment", Cipher: NewFakeCipher()}}},
    } {
        t.Run(name, func(t *testing.T) {
            defer func() {
                recoveredErr, isErr := recover().(*exception.Error)
                if false == isErr || "encrypt module database needs a cipher" != recoveredErr.Message() || "ModuleConfig.Cipher" != recoveredErr.Context()["field"] {
                    t.Fatalf("expected the missing cipher named, got %v", recoveredErr)
                }
            }()

            NewModule(config).RegisterCliCommands(newFakeKernel())
        })
    }
}

type foreignDialect struct {
    schema.Dialect
}

func (instance foreignDialect) Name() dialect.Name {
    return dialect.SQLite
}

func newForeignDatabase() *bun.DB {
    return bun.NewDB(sql.OpenDB(fakeConnector{}), foreignDialect{Dialect: mysqldialect.New()})
}

func TestModule_StillRefusesADialectThatIsNeither(t *testing.T) {
    preserveRegistries(t)
    previousDefault := NewFakeCipher()
    previousNamed := NewFakeCipher()
    installCipher(t, defaultCipherName, previousDefault)
    installCipher(t, "crm", previousNamed)

    for name, config := range map[string]ModuleConfig{
        "module":  {Cipher: NewFakeCipher(), Database: newForeignDatabase()},
        "context": {Contexts: []CommandContextConfig{{Name: "crm", Cipher: NewFakeCipher()}, {Name: "billing", Cipher: NewFakeCipher(), Database: newForeignDatabase()}}},
    } {
        t.Run(name, func(t *testing.T) {
            assertPanicsWithMessage(t, "encrypt module database requires a mysql or pgsql dialect", func() {
                NewModule(config).RegisterServices(newModuleRegistrar())
            })

            resolvedDefault, _ := cipherByName(defaultCipherName)
            resolvedNamed, _ := cipherByName("crm")
            if previousDefault != resolvedDefault || previousNamed != resolvedNamed {
                t.Fatalf("expected the refused registration to leave the table as it was")
            }
        })
    }
}

func newPgSqlDatabase() *bun.DB {
    return bun.NewDB(sql.OpenDB(fakeConnector{}), pgSqlNamedDialect{Dialect: mysqldialect.New()})
}

func TestModule_AdmitsAPostgreSqlDatabase(t *testing.T) {
    preserveRegistries(t)

    NewModule(ModuleConfig{
        Cipher:   NewFakeCipher(),
        Database: newPgSqlDatabase(),
        Contexts: []CommandContextConfig{{Name: "crm", Cipher: NewFakeCipher(), Database: newPgSqlDatabase()}},
    }).RegisterServices(newModuleRegistrar())

    if _, resolveErr := cipherByName("crm"); nil != resolveErr {
        t.Fatalf("expected the context installed, got %v", resolveErr)
    }
}

func TestModule_ASecondModuleWithACipherInOneApplicationInstallsNothing(t *testing.T) {
    preserveRegistries(t)
    installCipher(t, defaultCipherName, NewFakeCipher())
    first := NewFakeCipher()
    registrar := newModuleRegistrar()

    NewModule(ModuleConfig{Cipher: first}).RegisterServices(registrar)

    assertPanics(t, func() {
        NewModule(ModuleConfig{Cipher: NewFakeCipher(), Contexts: []CommandContextConfig{{Name: "crm", Cipher: NewFakeCipher()}}}).RegisterServices(registrar)
    })

    resolved, resolveErr := cipherByName(defaultCipherName)
    if nil != resolveErr || first != resolved {
        t.Fatalf("expected the first module's cipher kept: %v %v", resolved, resolveErr)
    }

    if _, namedErr := cipherByName("crm"); nil == namedErr {
        t.Fatalf("expected the refused module's context left uninstalled")
    }
}

func TestModule_RefusesATypedNilCipher(t *testing.T) {
    preserveRegistries(t)
    var cipherInstance *fakeCipher

    assertPanicsWithMessage(t, "encrypt module cipher is a typed nil", func() {
        NewModule(ModuleConfig{Cipher: cipherInstance}).RegisterServices(newModuleRegistrar())
    })
}

func TestModule_RefusesARepeatedContextName(t *testing.T) {
    preserveRegistries(t)
    assertPanicsWithMessage(t, "encrypt module context name is repeated", func() {
        NewModule(ModuleConfig{
            Contexts: []CommandContextConfig{
                {Name: "payment", Cipher: NewFakeCipher()},
                {Name: "payment", Cipher: NewFakeCipher()},
            },
        }).RegisterServices(newModuleRegistrar())
    })
}

func TestModule_ACipherWithoutADatabaseInstallsTheCipherAndRegistersNoCommand(t *testing.T) {
    preserveRegistries(t)
    installCipher(t, defaultCipherName, NewFakeCipher())
    cipher := NewCipher(NewStaticKeyProvider(KeyRing{CurrentKeyId: "v1", Keys: map[string][]byte{"v1": newKey(1)}}))
    module := NewModule(ModuleConfig{Cipher: cipher})

    module.RegisterServices(newModuleRegistrar())

    stored, valueErr := EncryptedString("personal data").Value()
    if nil != valueErr {
        t.Fatalf("expected the column to seal through the installed cipher: %v", valueErr)
    }

    if "personal data" == string(stored.([]byte)) {
        t.Fatalf("expected the value sealed, got the plaintext")
    }

    opened, openErr := cipher.Decrypt(string(stored.([]byte)))
    if nil != openErr || "personal data" != opened {
        t.Fatalf("expected the module's cipher to have sealed the value: %q %v", opened, openErr)
    }

    resolved, resolveErr := cipherByName(defaultCipherName)
    if nil != resolveErr || cipher != resolved {
        t.Fatalf("expected the module's cipher installed as the default: %v %v", resolved, resolveErr)
    }

    if commands := module.RegisterCliCommands(newFakeKernel()); nil != commands {
        t.Fatalf("expected no command without a database, got %d", len(commands))
    }
}

func TestModule_PublishesTheDefaultCipherAsAService(t *testing.T) {
    preserveRegistries(t)
    installCipher(t, defaultCipherName, NewFakeCipher())
    cipher := NewFakeCipher()
    registrar := newModuleRegistrar()

    NewModule(ModuleConfig{Cipher: cipher}).RegisterServices(registrar)

    resolved, resolveErr := container.FromResolver[Cipher](t.Context(), registrar.Container, ServiceCipher)
    if nil != resolveErr || cipher != resolved {
        t.Fatalf("expected the default cipher under ServiceCipher: %v %v", resolved, resolveErr)
    }
}

func TestModule_ASecondRegistrationReplacesTheDefaultCipher(t *testing.T) {
    preserveRegistries(t)
    installCipher(t, defaultCipherName, NewFakeCipher())
    first := NewFakeCipher()
    second := NewFakeCipher()

    NewModule(ModuleConfig{Cipher: first}).RegisterServices(newModuleRegistrar())
    NewModule(ModuleConfig{Cipher: second}).RegisterServices(newModuleRegistrar())

    resolved, resolveErr := cipherByName(defaultCipherName)
    if nil != resolveErr || second != resolved {
        t.Fatalf("expected the second registration's cipher: %v %v", resolved, resolveErr)
    }
}

func TestModule_AContextWithoutADatabaseInstallsItsCipherAndRegistersNoCommand(t *testing.T) {
    preserveRegistries(t)
    installCipher(t, "crm", NewFakeCipher())
    cipher := NewFakeCipher()
    module := NewModule(ModuleConfig{Contexts: []CommandContextConfig{{Name: "crm", Cipher: cipher}}})

    module.RegisterServices(newModuleRegistrar())

    resolved, resolveErr := cipherByName("crm")
    if nil != resolveErr || cipher != resolved {
        t.Fatalf("expected the context's cipher under its name: %v %v", resolved, resolveErr)
    }

    if commands := module.RegisterCliCommands(newFakeKernel()); nil != commands {
        t.Fatalf("expected no command for a context without a database, got %d", len(commands))
    }
}

func TestModule_ASecondRegistrationReplacesTheWholeCipherAndBindingTables(t *testing.T) {
    preserveRegistries(t)

    first := NewFakeCipher()
    NewModule(ModuleConfig{
        Cipher:       first,
        Contexts:     []CommandContextConfig{{Name: "test:crm", Cipher: NewFakeCipher()}},
        SealBindings: []SealBindingConfig{{Reference: crmIbanBinding{}}, {Reference: defaultSecretBinding{}}},
    }).RegisterServices(newModuleRegistrar())

    crmCipher := NewFakeCipher()
    NewModule(ModuleConfig{
        Contexts:     []CommandContextConfig{{Name: "test:crm", Cipher: crmCipher}},
        SealBindings: []SealBindingConfig{{Reference: crmEmailBinding{}}},
    }).RegisterServices(newModuleRegistrar())

    if _, defaultErr := cipherByName(defaultCipherName); nil == defaultErr {
        t.Fatalf("expected the earlier registration's default cipher gone")
    }

    if resolved, resolveErr := cipherByName("test:crm"); nil != resolveErr || crmCipher != resolved {
        t.Fatalf("expected the later registration's compartment: %v %v", resolved, resolveErr)
    }

    if _, declared := sealBindingOf(reflect.TypeOf(crmIbanBinding{})); true == declared {
        t.Fatalf("expected the earlier registration's binding gone")
    }

    if _, declared := sealBindingOf(reflect.TypeOf(defaultSecretBinding{})); true == declared {
        t.Fatalf("expected the earlier registration's default binding gone")
    }

    if binding, declared := sealBindingOf(reflect.TypeOf(crmEmailBinding{})); false == declared || "customer.email" != binding.label {
        t.Fatalf("expected the later registration's binding: %+v %v", binding, declared)
    }
}

func TestModule_ARefusedRegistrationInstallsNothing(t *testing.T) {
    preserveRegistries(t)
    previous := NewFakeCipher()
    installCipher(t, "crm", previous)

    assertPanics(t, func() {
        NewModule(ModuleConfig{
            Contexts: []CommandContextConfig{
                {Name: "crm", Cipher: NewFakeCipher()},
                {Name: "", Cipher: NewFakeCipher()},
            },
        }).RegisterServices(newModuleRegistrar())
    })

    resolved, resolveErr := cipherByName("crm")
    if nil != resolveErr || previous != resolved {
        t.Fatalf("expected the refused registration to leave the entry as it was: %v %v", resolved, resolveErr)
    }
}

func TestModule_RegisterCliCommandsExposesEncryptDatabaseCommand(t *testing.T) {
    cipher := NewCipher(NewStaticKeyProvider(KeyRing{CurrentKeyId: "v1", Keys: map[string][]byte{"v1": newKey(1)}}))

    commands := NewModule(ModuleConfig{Database: newMysqlDatabase(), Cipher: cipher}).RegisterCliCommands(newFakeKernel())

    if 1 != len(commands) {
        t.Fatalf("expected exactly one command, got %d", len(commands))
    }

    if "melody:encrypt:database" != commands[0].Name() {
        t.Fatalf("expected the melody:encrypt:database command, got %q", commands[0].Name())
    }
}

func TestModule_RegisterCliCommandsComposesTheDefaultAndContexts(t *testing.T) {
    database := newMysqlDatabase()

    module := NewModule(ModuleConfig{
        Database: database,
        Cipher:   NewFakeCipher(),
        Contexts: []CommandContextConfig{
            {Name: "platform", Database: database, Cipher: NewFakeCipher()},
            {Name: "payment", Database: database, Cipher: NewFakeCipher()},
        },
    })

    commands := module.RegisterCliCommands(newFakeKernel())

    names := make(map[string]bool, len(commands))
    for _, command := range commands {
        names[command.Name()] = true
    }

    if false == names["melody:encrypt:database"] {
        t.Fatalf("expected the unsuffixed command, got: %v", names)
    }

    if false == names["melody:encrypt:database:platform"] || false == names["melody:encrypt:database:payment"] {
        t.Fatalf("expected the per-context commands, got: %v", names)
    }
}

func TestModule_RegisterCliCommandsPanicsOnInvalidContext(t *testing.T) {
    database := newMysqlDatabase()

    assertPanics(t, func() {
        NewModule(ModuleConfig{
            Contexts: []CommandContextConfig{{Name: "", Database: database, Cipher: NewFakeCipher()}},
        }).RegisterCliCommands(newFakeKernel())
    })

    assertPanics(t, func() {
        NewModule(ModuleConfig{
            Contexts: []CommandContextConfig{{Name: "payment"}},
        }).RegisterCliCommands(newFakeKernel())
    })
}

func newFakeKernel() *fakeKernel {
    return &fakeKernel{serviceContainer: container.NewContainer(container.ContainerConfig{}), environment: melodyconfig.EnvironmentDevelopment}
}

type fakeKernel struct {
    serviceContainer containercontract.Container
    environment      string
}

func (instance *fakeKernel) Environment() string {
    return instance.environment
}

func (instance *fakeKernel) DebugMode() bool {
    return false
}

func (instance *fakeKernel) ServiceContainer() containercontract.Container {
    return instance.serviceContainer
}

func (instance *fakeKernel) EventDispatcher() eventcontract.EventDispatcher {
    return nil
}

func (instance *fakeKernel) Config() configcontract.Configuration {
    return nil
}

func (instance *fakeKernel) HttpRouter() httpcontract.Router {
    return nil
}

func (instance *fakeKernel) BootRuntime() containercontract.Runtime {
    return nil
}

func (instance *fakeKernel) Clock() clockcontract.Clock {
    return nil
}

var _ kernelcontract.Kernel = (*fakeKernel)(nil)

func runEncryptCommand(t *testing.T, command clicontract.Command, arguments []string) error {
    t.Helper()

    serviceContainer := container.NewContainer(container.ContainerConfig{})
    runtimeInstance := runtime.NewRun(context.Background(), serviceContainer.NewScope())

    capturing := &capturingCommand{Command: command, runtimeInstance: runtimeInstance}

    if executeErr := melodycli.DispatchCommand(
        context.Background(),
        capturing,
        runtimeInstance,
        arguments,
        io.Discard,
        melodycli.DispatchOptions{},
    ); nil != executeErr {
        t.Fatalf("cli command execution failed: %v", executeErr)
    }

    return capturing.capturedErr
}

func assertPanicsWithMessage(t *testing.T, expected string, callback func()) {
    t.Helper()

    defer func() {
        recovered := recover()
        if nil == recovered {
            t.Fatalf("expected a panic containing %q", expected)
        }

        if false == strings.Contains(fmt.Sprintf("%v", recovered), expected) {
            t.Fatalf("expected the panic to mention %q, got %v", expected, recovered)
        }
    }()

    callback()
}

func TestModule_RegisterCliCommandsDoesNotInvokeDatabaseFactory(t *testing.T) {
    database := newMysqlDatabase()

    factoryCalls := 0
    module := NewModule(ModuleConfig{
        Cipher: NewFakeCipher(),
        DatabaseFactory: func(runtimeInstance containercontract.Runtime) (*bun.DB, error) {
            if nil == runtimeInstance {
                t.Errorf("expected the run's runtime, got nil")
            }

            factoryCalls++

            return database, nil
        },
    })

    commands := module.RegisterCliCommands(newFakeKernel())

    if 0 != factoryCalls {
        t.Fatalf("expected the database factory to stay untouched at RegisterCliCommands, got %d calls", factoryCalls)
    }

    if 1 != len(commands) || "melody:encrypt:database" != commands[0].Name() {
        t.Fatalf("expected the melody:encrypt:database command from the factory, got %+v", commands)
    }

    _ = runEncryptCommand(t, commands[0], []string{commands[0].Name(), "--table=accounts", "--column=email"})
    _ = runEncryptCommand(t, commands[0], []string{commands[0].Name(), "--table=accounts", "--column=email"})

    if 1 != factoryCalls {
        t.Fatalf("expected exactly one factory evaluation across two command runs, got %d", factoryCalls)
    }
}

func TestModule_RegisterCliCommandsBuildsPerContextFromFactory(t *testing.T) {
    database := newMysqlDatabase()

    factoryCalls := 0
    module := NewModule(ModuleConfig{
        Contexts: []CommandContextConfig{
            {
                Name:   "payment",
                Cipher: NewFakeCipher(),
                DatabaseFactory: func(runtimeInstance containercontract.Runtime) (*bun.DB, error) {
                    factoryCalls++

                    return database, nil
                },
            },
        },
    })

    commands := module.RegisterCliCommands(newFakeKernel())

    if 0 != factoryCalls {
        t.Fatalf("expected the per-context database factory to stay untouched at RegisterCliCommands, got %d calls", factoryCalls)
    }

    if 1 != len(commands) || "melody:encrypt:database:payment" != commands[0].Name() {
        t.Fatalf("expected the per-context command from the factory, got %+v", commands)
    }

    _ = runEncryptCommand(t, commands[0], []string{commands[0].Name(), "--table=accounts", "--column=email"})

    if 1 != factoryCalls {
        t.Fatalf("expected the per-context factory to be evaluated at the first command run, got %d calls", factoryCalls)
    }
}

func TestModule_RegisterCliCommandsPanicsOnDatabaseAndFactoryBothSet(t *testing.T) {
    assertPanicsWithMessage(t, "encrypt module received both a database and a database factory - set exactly one", func() {
        NewModule(ModuleConfig{
            Database: newMysqlDatabase(),
            Cipher:   NewFakeCipher(),
            DatabaseFactory: func(runtimeInstance containercontract.Runtime) (*bun.DB, error) {
                return newMysqlDatabase(), nil
            },
        }).RegisterCliCommands(newFakeKernel())
    })
}

func TestModule_RegisterCliCommandsPanicsOnContextDatabaseAndFactoryBothSet(t *testing.T) {
    defer func() {
        recovered := recover()
        if nil == recovered {
            t.Fatal("expected a panic for a context with both a database and a database factory")
        }

        exceptionErr, ok := recovered.(*exception.Error)
        if false == ok {
            t.Fatalf("expected an *exception.Error panic, got %T", recovered)
        }

        if "encrypt module context received both a database and a database factory - set exactly one" != exceptionErr.Message() {
            t.Fatalf("unexpected panic message %q", exceptionErr.Message())
        }

        if "payment" != exceptionErr.Context()["context"] {
            t.Fatalf("expected the context name on the panic, got %v", exceptionErr.Context())
        }
    }()

    NewModule(ModuleConfig{
        Contexts: []CommandContextConfig{
            {
                Name:     "payment",
                Database: newMysqlDatabase(),
                Cipher:   NewFakeCipher(),
                DatabaseFactory: func(runtimeInstance containercontract.Runtime) (*bun.DB, error) {
                    return newMysqlDatabase(), nil
                },
            },
        },
    }).RegisterCliCommands(newFakeKernel())
}

func TestModule_CommandRunSurfacesDatabaseFactoryError(t *testing.T) {
    module := NewModule(ModuleConfig{
        Cipher: NewFakeCipher(),
        DatabaseFactory: func(runtimeInstance containercontract.Runtime) (*bun.DB, error) {
            return nil, errFactory
        },
    })

    commands := module.RegisterCliCommands(newFakeKernel())

    if 1 != len(commands) {
        t.Fatalf("expected the command to register despite the failing factory, got %d commands", len(commands))
    }

    runErr := runEncryptCommand(t, commands[0], []string{commands[0].Name(), "--table=accounts", "--column=email"})

    if nil == runErr {
        t.Fatalf("expected the factory failure to surface from the command run")
    }

    if false == strings.Contains(runErr.Error(), "encrypt module database factory failed") {
        t.Fatalf("expected the descriptive factory error, got %v", runErr)
    }

    if false == errors.Is(runErr, errFactory) {
        t.Fatalf("expected the factory cause to stay wrapped, got %v", runErr)
    }
}

func TestModule_CommandRunSurfacesContextNameOnFactoryError(t *testing.T) {
    module := NewModule(ModuleConfig{
        Contexts: []CommandContextConfig{
            {
                Name:   "payment",
                Cipher: NewFakeCipher(),
                DatabaseFactory: func(runtimeInstance containercontract.Runtime) (*bun.DB, error) {
                    return nil, errFactory
                },
            },
        },
    })

    commands := module.RegisterCliCommands(newFakeKernel())

    if 1 != len(commands) {
        t.Fatalf("expected the per-context command to register despite the failing factory, got %d commands", len(commands))
    }

    runErr := runEncryptCommand(t, commands[0], []string{commands[0].Name(), "--table=accounts", "--column=email"})

    var exceptionErr *exception.Error
    if false == errors.As(runErr, &exceptionErr) {
        t.Fatalf("expected an exception error from the factory failure, got %v", runErr)
    }

    if "encrypt module database factory failed" != exceptionErr.Message() {
        t.Fatalf("expected the descriptive factory error, got %q", exceptionErr.Message())
    }

    if "payment" != exceptionErr.Context()["context"] {
        t.Fatalf("expected the context name on the factory error, got %v", exceptionErr.Context())
    }
}

func TestModule_RegisterCliCommandsPanicsOnFactoryWithoutCipher(t *testing.T) {
    assertPanics(t, func() {
        NewModule(ModuleConfig{
            DatabaseFactory: func(runtimeInstance containercontract.Runtime) (*bun.DB, error) {
                return newMysqlDatabase(), nil
            },
        }).RegisterCliCommands(newFakeKernel())
    })
}

var errFactory = &factoryError{}

type factoryError struct{}

func (instance *factoryError) Error() string {
    return "factory failed"
}

type factoryContextKey struct{}

func TestModule_TheFactoryResolvesUnderTheRunsContext(t *testing.T) {
    observed := make(chan any, 1)
    observedRuntime := make(chan containercontract.Runtime, 1)

    module := NewModule(ModuleConfig{
        Cipher: NewFakeCipher(),
        DatabaseFactory: func(runtimeInstance containercontract.Runtime) (*bun.DB, error) {
            observed <- runtimeInstance.Context().Value(factoryContextKey{})
            observedRuntime <- runtimeInstance

            return newMysqlDatabase(), nil
        },
    })

    commands := module.RegisterCliCommands(newFakeKernel())

    command, isCommand := commands[0].(*EncryptDatabaseCommand)
    if false == isCommand {
        t.Fatalf("expected the encrypt database command, got %T", commands[0])
    }

    runContext := context.WithValue(t.Context(), factoryContextKey{}, "run")

    runRuntime := testRuntimeUnder(runContext)
    if _, resolveErr := command.resolveMigrator(runRuntime); nil != resolveErr {
        t.Fatalf("unexpected resolve error: %v", resolveErr)
    }

    if "run" != <-observed {
        t.Fatalf("expected the factory to receive the run's context")
    }

    if runRuntime != <-observedRuntime {
        t.Fatalf("expected the factory handed the run's own runtime")
    }
}

type labelBinding struct {
    label string
}

func (instance labelBinding) CipherName() string {
    return "test:crm"
}

func (instance labelBinding) SealBinding() string {
    return instance.label
}

type pointerBinding struct{}

func (instance *pointerBinding) CipherName() string {
    return "test:crm"
}

func (instance *pointerBinding) SealBinding() string {
    return "customer.pointer"
}

type otherCompartmentBinding struct{}

func (instance otherCompartmentBinding) CipherName() string {
    return "test:other"
}

func (instance otherCompartmentBinding) SealBinding() string {
    return "customer.other"
}

type emptyNameBinding struct{}

func (instance emptyNameBinding) CipherName() string {
    return ""
}

func (instance emptyNameBinding) SealBinding() string {
    return "customer.empty"
}

type badLabelBinding struct{}

func (instance badLabelBinding) CipherName() string {
    return "test:crm"
}

func (instance badLabelBinding) SealBinding() string {
    return "users"
}

type pointerDefaultBinding struct {
    *DefaultCipherReference
}

func (instance pointerDefaultBinding) SealBinding() string {
    return "users.pointer_default"
}

type secondCompartmentIbanBinding struct{}

func (instance secondCompartmentIbanBinding) CipherName() string {
    return "test:crm2"
}

func (instance secondCompartmentIbanBinding) SealBinding() string {
    return "customer.iban"
}

type sameLabelBinding struct{}

func (instance sameLabelBinding) CipherName() string {
    return "test:crm"
}

func (instance sameLabelBinding) SealBinding() string {
    return "customer.iban"
}

func withDefaultCipher(config ModuleConfig) ModuleConfig {
    config.Cipher = NewCipher(NewStaticKeyProvider(KeyRing{CurrentKeyId: "v1", Keys: map[string][]byte{"v1": newKey(1)}}))

    return config
}

func newBindingModuleConfig(bindings ...SealBindingConfig) ModuleConfig {
    return ModuleConfig{
        Contexts:     []CommandContextConfig{{Name: "test:crm", Cipher: NewCipher(NewStaticKeyProvider(KeyRing{CurrentKeyId: "crm-v1", Keys: map[string][]byte{"crm-v1": newKey(11)}}))}},
        SealBindings: bindings,
    }
}

func TestModule_RefusesASealBindingItCannotHold(t *testing.T) {
    preserveRegistries(t)
    valid := SealBindingConfig{Reference: crmIbanBinding{}}

    cases := map[string]ModuleConfig{
        "a nil Reference":                   newBindingModuleConfig(valid, SealBindingConfig{}),
        "a typed nil Reference":             newBindingModuleConfig(valid, SealBindingConfig{Reference: (*pointerBinding)(nil)}),
        "a pointer marker":                  newBindingModuleConfig(valid, SealBindingConfig{Reference: &pointerBinding{}}),
        "an unknown cipher name":            newBindingModuleConfig(valid, SealBindingConfig{Reference: otherCompartmentBinding{}}),
        "an empty name without the default": withDefaultCipher(newBindingModuleConfig(valid, SealBindingConfig{Reference: emptyNameBinding{}})),
        "the default with no Cipher":        newBindingModuleConfig(valid, SealBindingConfig{Reference: defaultSecretBinding{}}),
        "the marker twice":                  newBindingModuleConfig(valid, SealBindingConfig{Reference: crmIbanBinding{}}),
        "a marker with fields":              newBindingModuleConfig(valid, SealBindingConfig{Reference: labelBinding{label: "customer.fields"}}),
        "DefaultCipherReference by pointer": withDefaultCipher(newBindingModuleConfig(valid, SealBindingConfig{Reference: pointerDefaultBinding{}})),
        "a label outside the grammar":       newBindingModuleConfig(valid, SealBindingConfig{Reference: badLabelBinding{}}),
        "the label twice in a compartment":  newBindingModuleConfig(valid, SealBindingConfig{Reference: sameLabelBinding{}}),
    }

    oneCipherTwoNames := newBindingModuleConfig(valid, SealBindingConfig{Reference: secondCompartmentIbanBinding{}})
    oneCipherTwoNames.Contexts = append(oneCipherTwoNames.Contexts, CommandContextConfig{Name: "test:crm2", Cipher: oneCipherTwoNames.Contexts[0].Cipher})
    cases["the label twice over one cipher under two names"] = oneCipherTwoNames

    wrapped := newBindingModuleConfig(valid)
    wrapped.Contexts[0].Cipher = wrappedCipher{Cipher: wrapped.Contexts[0].Cipher}
    cases["a wrapped cipher"] = ModuleConfig{Contexts: wrapped.Contexts, SealBindings: []SealBindingConfig{valid}}

    reasons := map[string]string{
        "a nil Reference":                                 "has no Reference",
        "a typed nil Reference":                           "is a pointer",
        "a pointer marker":                                "is a pointer",
        "an unknown cipher name":                          "does not install",
        "an empty name without the default":               "without embedding DefaultCipherReference",
        "the default with no Cipher":                      "does not install",
        "the marker twice":                                "declares a marker twice",
        "the label twice in a compartment":                "declares a label twice",
        "a wrapped cipher":                                "needs the package cipher",
        "a marker with fields":                            "holds fields",
        "DefaultCipherReference by pointer":               "embeds DefaultCipherReference by pointer",
        "a label outside the grammar":                     "label must match",
        "the label twice over one cipher under two names": "declares a label twice",
    }

    for name, config := range cases {
        t.Run(name, func(t *testing.T) {
            reason := reasons[name]

            assertPanicsWithMessage(t, reason, func() {
                NewModule(config).RegisterServices(newModuleRegistrar())
            })

            expectedIndex := 1
            if "a wrapped cipher" == name {
                expectedIndex = 0
            }

            refusalContext := recoverRefusalContext(t, func() {
                NewModule(config).RegisterServices(newModuleRegistrar())
            })

            if "ModuleConfig.SealBindings" != refusalContext["field"] || expectedIndex != refusalContext["index"] {
                t.Fatalf("expected the refusal to name ModuleConfig.SealBindings at %d, got %v", expectedIndex, refusalContext)
            }
        })
    }
}

func TestModule_InstallsNothingWhenASealBindingIsRefused(t *testing.T) {
    preserveRegistries(t)
    previous := NewFakeCipher()
    installCipher(t, "test:crm", previous)

    recoverRefusalContext(t, func() {
        NewModule(newBindingModuleConfig(SealBindingConfig{Reference: crmIbanBinding{}}, SealBindingConfig{Reference: badLabelBinding{}})).RegisterServices(newModuleRegistrar())
    })

    if resolved, _ := cipherByName("test:crm"); previous != resolved {
        t.Fatalf("expected the cipher table left as it was")
    }

    if _, declared := sealBindingOf(reflect.TypeOf(crmIbanBinding{})); true == declared {
        t.Fatalf("expected no binding installed")
    }
}

func TestModule_ALaterRegistrationReplacesABinding(t *testing.T) {
    preserveRegistries(t)
    installCipher(t, "test:crm", NewFakeCipher())
    installSealBinding(t, crmIbanBinding{}, false)

    NewModule(newBindingModuleConfig(SealBindingConfig{Reference: crmIbanBinding{}})).RegisterServices(newModuleRegistrar())

    if binding, declared := sealBindingOf(reflect.TypeOf(crmIbanBinding{})); false == declared || false == binding.refuseUnbound || "customer.iban" != binding.label {
        t.Fatalf("expected the later registration's binding, got %+v (declared %v)", binding, declared)
    }
}

func TestSealBindingConfig_UnboundAdmittedIsTheDoorOfTheRefusal(t *testing.T) {
    preserveRegistries(t)
    installCipher(t, "test:crm", NewFakeCipher())

    NewModule(newBindingModuleConfig(SealBindingConfig{Reference: crmIbanBinding{}, UnboundAdmitted: true})).RegisterServices(newModuleRegistrar())

    if binding, declared := sealBindingOf(reflect.TypeOf(crmIbanBinding{})); false == declared || true == binding.refuseUnbound {
        t.Fatalf("expected the door to admit unbound values, got %+v (declared %v)", binding, declared)
    }
}

func TestSealBindingLabelPattern_AdmitsOneSpellingPerColumn(t *testing.T) {
    for _, label := range []string{"users.email", "melody_example_v4_two_factor.secret", strings.Repeat("a", 64) + "." + strings.Repeat("b", 64)} {
        if false == sealBindingLabelPattern.MatchString(label) {
            t.Fatalf("expected %q admitted", label)
        }
    }

    for _, label := range []string{"", "users", ".email", "users.", "users.email.x", "us ers.email", "users.e-mail", strings.Repeat("a", 65) + ".email", "users." + strings.Repeat("b", 65)} {
        if true == sealBindingLabelPattern.MatchString(label) {
            t.Fatalf("expected %q refused", label)
        }
    }
}

func TestModule_AdmitsOneLabelUnderTwoCiphers(t *testing.T) {
    preserveRegistries(t)
    config := newBindingModuleConfig(SealBindingConfig{Reference: crmIbanBinding{}}, SealBindingConfig{Reference: secondCompartmentIbanBinding{}})
    config.Contexts = append(config.Contexts, CommandContextConfig{Name: "test:crm2", Cipher: NewCipher(NewStaticKeyProvider(KeyRing{CurrentKeyId: "crm2-v1", Keys: map[string][]byte{"crm2-v1": newKey(13)}}))})

    installCipher(t, "test:crm", NewFakeCipher())
    installCipher(t, "test:crm2", NewFakeCipher())
    installSealBinding(t, crmIbanBinding{}, false)
    installSealBinding(t, secondCompartmentIbanBinding{}, false)

    NewModule(config).RegisterServices(newModuleRegistrar())
}

func TestModule_HandsEachCommandTheBindingsOfItsCompartment(t *testing.T) {
    database := newMysqlDatabase()

    module := NewModule(ModuleConfig{
        Database: database,
        Cipher:   NewFakeCipher(),
        Contexts: []CommandContextConfig{
            {Name: "test:crm", Database: database, Cipher: NewFakeCipher()},
        },
        SealBindings: []SealBindingConfig{
            {Reference: defaultSecretBinding{}},
            {Reference: crmIbanBinding{}},
            {Reference: crmEmailBinding{}, UnboundAdmitted: true},
        },
    })

    labelsByCommand := make(map[string][]string)
    for _, command := range module.RegisterCliCommands(newFakeKernel()) {
        labels := make([]string, 0)
        for label := range command.(*EncryptDatabaseCommand).sealBindingsByLabel {
            labels = append(labels, label)
        }

        sort.Strings(labels)
        labelsByCommand[command.Name()] = labels
    }

    if "[users.secret]" != fmt.Sprint(labelsByCommand["melody:encrypt:database"]) {
        t.Fatalf("expected the default command handed the default cipher's binding alone, got %v", labelsByCommand)
    }

    if "[customer.email customer.iban]" != fmt.Sprint(labelsByCommand["melody:encrypt:database:test:crm"]) {
        t.Fatalf("expected the crm command handed its own bindings, got %v", labelsByCommand)
    }

    if false != labelsByCommandUnboundAdmitted(module, "melody:encrypt:database:test:crm", "customer.iban") || true != labelsByCommandUnboundAdmitted(module, "melody:encrypt:database:test:crm", "customer.email") {
        t.Fatal("expected the crm command to carry each declaration's door as declared")
    }
}

func labelsByCommandUnboundAdmitted(module *Module, commandName string, label string) bool {
    for _, command := range module.RegisterCliCommands(newFakeKernel()) {
        if commandName == command.Name() {
            return command.(*EncryptDatabaseCommand).sealBindingsByLabel[label].UnboundAdmitted
        }
    }

    return false
}

func TestModule_AFactoryAnsweringNoDatabaseIsRefused(t *testing.T) {
    module := NewModule(ModuleConfig{
        Cipher: NewFakeCipher(),
        DatabaseFactory: func(runtimeInstance containercontract.Runtime) (*bun.DB, error) {
            return nil, nil
        },
    })

    command, isCommand := module.RegisterCliCommands(newFakeKernel())[0].(*EncryptDatabaseCommand)
    if false == isCommand {
        t.Fatalf("expected the encrypt database command")
    }

    if _, resolveErr := command.resolveMigrator(testRuntime()); nil == resolveErr || false == strings.Contains(resolveErr.Error(), "returned a nil database") {
        t.Fatalf("expected a factory answering no database refused, got %v", resolveErr)
    }
}

func TestModule_RefusesTheFakeCipherOutsideTheDevelopmentEnvironmentNamingTheField(t *testing.T) {
    for name, testCase := range map[string]struct {
        config ModuleConfig
        kernel kernelcontract.Kernel
        field  string
    }{
        "the default cipher in production": {config: ModuleConfig{Cipher: NewFakeCipher()}, kernel: &fakeKernel{environment: melodyconfig.EnvironmentProduction}, field: "ModuleConfig.Cipher"},
        "the default cipher in test":       {config: ModuleConfig{Cipher: NewFakeCipher()}, kernel: &fakeKernel{environment: "test"}, field: "ModuleConfig.Cipher"},
        "the default cipher with no kernel": {config: ModuleConfig{Cipher: NewFakeCipher()}, kernel: nil, field: "ModuleConfig.Cipher"},
        "a typed nil kernel":                {config: ModuleConfig{Cipher: NewFakeCipher()}, kernel: (*fakeKernel)(nil), field: "ModuleConfig.Cipher"},
        "a context's cipher in production":  {config: ModuleConfig{Contexts: []CommandContextConfig{{Name: "billing", Cipher: NewFakeCipher()}}}, kernel: &fakeKernel{environment: melodyconfig.EnvironmentProduction}, field: "CommandContextConfig.Cipher"},
    } {
        func() {
            defer func() {
                recovered := recover()
                recoveredErr, isError := recovered.(error)
                if false == isError {
                    t.Fatalf("%s: expected a refusal, got %v", name, recovered)
                }

                context := exception.LogContext(recoveredErr, exception.LogContextOptions{})
                if testCase.field != context["field"] || fakeCipherConstructorName != context["cipher"] || melodyconfig.EnvironmentDevelopment != context["admitted"] {
                    t.Fatalf("%s: expected the refusal to name %s and the fake cipher, got %v", name, testCase.field, context)
                }
            }()

            NewModule(testCase.config).RegisterCliCommands(testCase.kernel)
        }()
    }
}

func TestModule_AdmitsTheFakeCipherInTheDevelopmentEnvironmentAndARealCipherAnywhere(t *testing.T) {
    NewModule(ModuleConfig{Cipher: NewFakeCipher(), Contexts: []CommandContextConfig{{Name: "billing", Cipher: NewFakeCipher()}}}).RegisterCliCommands(newFakeKernel())

    NewModule(ModuleConfig{Cipher: newCrmCipher(t)}).RegisterCliCommands(&fakeKernel{environment: melodyconfig.EnvironmentProduction})
}

func TestModule_RefusesADecoratedFakeCipherOutsideDevelopment(t *testing.T) {
    defer func() {
        recovered := recover()
        if nil == recovered || false == strings.Contains(fmt.Sprint(recovered), "fake cipher") {
            t.Fatalf("expected the decorated fake refused outside development, got %v", recovered)
        }
    }()

    NewModule(ModuleConfig{Cipher: &unwrappingCipher{inner: NewFakeCipher()}}).refuseFakeCipherOutsideDevelopment("")
}

func TestModule_NameIsTheExportedModuleName(t *testing.T) {
    if "bunorm.encrypt" != ModuleName || ModuleName != (&Module{}).Name() {
        t.Fatalf("expected the module named by ModuleName, got %q", (&Module{}).Name())
    }
}

type configuredModuleRegistrar struct {
    moduleRegistrar
    environment string
}

func (instance configuredModuleRegistrar) Environment() string {
    return instance.environment
}

func TestModule_RegisterServicesRefusesTheFakeCipherOutsideDevelopmentBeforeInstallingIt(t *testing.T) {
    preserveRegistries(t)
    replaceRegistries(map[string]Cipher{}, map[reflect.Type]sealBinding{})

    func() {
        defer func() {
            recovered := recover()
            if nil == recovered || false == strings.Contains(fmt.Sprint(recovered), "fake cipher") {
                t.Fatalf("expected the fake refused at RegisterServices, got %v", recovered)
            }
        }()

        NewModule(ModuleConfig{Cipher: NewFakeCipher()}).RegisterServices(configuredModuleRegistrar{moduleRegistrar: newModuleRegistrar(), environment: melodyconfig.EnvironmentProduction})
    }()

    if installed, _ := cipherByName(defaultCipherName); nil != installed {
        t.Fatalf("expected nothing installed after the refusal, got %T", installed)
    }

    NewModule(ModuleConfig{Cipher: NewFakeCipher()}).RegisterServices(configuredModuleRegistrar{moduleRegistrar: newModuleRegistrar(), environment: melodyconfig.EnvironmentDevelopment})

    if installed, _ := cipherByName(defaultCipherName); false == isFakeCipher(installed) {
        t.Fatalf("expected the fake installed in development, got %T", installed)
    }
}

func TestModule_ALateFakeCipherRefusalWithdrawsTheCiphersItsRegisterServicesInstalled(t *testing.T) {
    preserveRegistries(t)

    module := NewModule(ModuleConfig{Cipher: NewFakeCipher()})
    module.RegisterServices(newModuleRegistrar())

    func() {
        defer func() {
            if recovered := recover(); nil == recovered {
                t.Fatal("expected the fake refused at RegisterCliCommands")
            }
        }()

        module.RegisterCliCommands(&fakeKernel{environment: melodyconfig.EnvironmentProduction})
    }()

    if installed, _ := cipherByName(defaultCipherName); nil != installed {
        t.Fatalf("expected the recovered refusal to leave no cipher installed, got %T", installed)
    }
}
