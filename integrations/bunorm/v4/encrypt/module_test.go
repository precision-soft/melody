package encrypt

import (
    "context"
    "errors"
    "fmt"
    "reflect"
    "sort"
    "strings"
    "testing"

    clockcontract "github.com/precision-soft/melody/v4/clock/contract"
    melodyconfig "github.com/precision-soft/melody/v4/config"
    configcontract "github.com/precision-soft/melody/v4/config/contract"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    eventcontract "github.com/precision-soft/melody/v4/event/contract"
    "github.com/precision-soft/melody/v4/exception"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    kernelcontract "github.com/precision-soft/melody/v4/kernel/contract"
    "github.com/uptrace/bun"
)

func TestModule_RefusesAConfigWithNoCipherAndNoContexts(t *testing.T) {
    preserveRegistries(t)
    assertPanicsWithMessage(t, "encrypt module needs a cipher or at least one context", func() {
        NewModule(ModuleConfig{}).RegisterServices(newModuleRegistrar())
    })

    assertPanicsWithMessage(t, "encrypt module needs a cipher or at least one context", func() {
        NewModule(ModuleConfig{}).cliCommands(newFakeKernel())
    })
}

func TestModule_RefusesADatabaseWithoutACipher(t *testing.T) {
    factory := func(runtimeInstance containercontract.Runtime) (*bun.DB, error) {
        return newMysqlDatabase(), nil
    }

    for name, config := range map[string]ModuleConfig{
        "database":                  {Database: newMysqlDatabase()},
        "factory":                   {DatabaseFactory: factory},
        "database beside a context": {Database: newMysqlDatabase(), Contexts: []CommandContextConfig{{Name: "payment", Cipher: newFakeCipher()}}},
    } {
        t.Run(name, func(t *testing.T) {
            defer func() {
                recoveredErr, isErr := recover().(*exception.Error)
                if false == isErr || "encrypt module database needs a cipher" != recoveredErr.Message() || "ModuleConfig.Cipher" != recoveredErr.Context()["field"] {
                    t.Fatalf("expected the missing cipher named, got %v", recoveredErr)
                }
            }()

            NewModule(config).cliCommands(newFakeKernel())
        })
    }
}

func TestModule_StillRefusesADialectThatIsNeither(t *testing.T) {
    preserveRegistries(t)
    previousDefault := newFakeCipher()
    previousNamed := newFakeCipher()
    installCipher(t, defaultCipherName, previousDefault)
    installCipher(t, "crm", previousNamed)

    for name, config := range map[string]ModuleConfig{
        "module":  {Cipher: newFakeCipher(), Database: newForeignDatabase()},
        "context": {Contexts: []CommandContextConfig{{Name: "crm", Cipher: newFakeCipher()}, {Name: "billing", Cipher: newFakeCipher(), Database: newForeignDatabase()}}},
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

func TestModule_AdmitsAPostgreSqlDatabase(t *testing.T) {
    preserveRegistries(t)

    NewModule(ModuleConfig{
        Cipher:   newFakeCipher(),
        Database: newPgSqlDatabase(),
        Contexts: []CommandContextConfig{{Name: "crm", Cipher: newFakeCipher(), Database: newPgSqlDatabase()}},
    }).RegisterServices(newModuleRegistrar())

    if _, resolveErr := cipherByName("crm"); nil != resolveErr {
        t.Fatalf("expected the context installed, got %v", resolveErr)
    }
}

func TestModule_ASecondModuleWithACipherInOneApplicationInstallsNothing(t *testing.T) {
    preserveRegistries(t)
    installCipher(t, defaultCipherName, newFakeCipher())
    first := newFakeCipher()
    registrar := newModuleRegistrar()

    NewModule(ModuleConfig{Cipher: first}).RegisterServices(registrar)

    assertPanics(t, func() {
        NewModule(ModuleConfig{Cipher: newFakeCipher(), Contexts: []CommandContextConfig{{Name: "crm", Cipher: newFakeCipher()}}}).RegisterServices(registrar)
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
                {Name: "payment", Cipher: newFakeCipher()},
                {Name: "payment", Cipher: newFakeCipher()},
            },
        }).RegisterServices(newModuleRegistrar())
    })
}

func TestModule_RefusesAContextNameOutsideTheCommandNameGrammar(t *testing.T) {
    for _, name := range []string{"pay ment", "pay:ment", "Payment", "1payment", "pay\x1bment", "-payment"} {
        t.Run(name, func(t *testing.T) {
            preserveRegistries(t)

            defer func() {
                recoveredErr, isError := recover().(error)
                if false == isError || false == strings.Contains(recoveredErr.Error(), "encrypt module context name is not a lower-case ascii letter") {
                    t.Fatalf("expected the context name %q refused, got %v", name, recoveredErr)
                }

                context := exception.FromError(recoveredErr).Context()
                if "CommandContextConfig.Name" != context["field"] || 0 != context["index"] {
                    t.Fatalf("expected the refusal to name the field and the index, got %v", context)
                }
            }()

            NewModule(ModuleConfig{Contexts: []CommandContextConfig{{Name: name, Cipher: newFakeCipher()}}}).RegisterServices(newModuleRegistrar())
        })
    }
}

func TestModule_ACipherWithoutADatabaseInstallsTheCipherAndRegistersNoCommand(t *testing.T) {
    preserveRegistries(t)
    installCipher(t, defaultCipherName, newFakeCipher())
    cipher := NewCipher(NewStaticKeyProvider(KeyRing{CurrentKeyId: "v1", Keys: map[string][]byte{"v1": newKey(1)}}), CipherConfig{})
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

    if commands := module.cliCommands(newFakeKernel()); nil != commands {
        t.Fatalf("expected no command without a database, got %d", len(commands))
    }
}

func TestModule_PublishesTheDefaultCipherAsAService(t *testing.T) {
    preserveRegistries(t)
    installCipher(t, defaultCipherName, newFakeCipher())
    cipher := newFakeCipher()
    registrar := newModuleRegistrar()

    NewModule(ModuleConfig{Cipher: cipher}).RegisterServices(registrar)

    resolved, resolveErr := container.FromResolver[Cipher](t.Context(), registrar.Container, ServiceCipher)
    if nil != resolveErr || cipher != resolved {
        t.Fatalf("expected the default cipher under ServiceCipher: %v %v", resolved, resolveErr)
    }
}

func TestModule_ASecondRegistrationReplacesTheDefaultCipher(t *testing.T) {
    preserveRegistries(t)
    installCipher(t, defaultCipherName, newFakeCipher())
    first := newFakeCipher()
    second := newFakeCipher()

    NewModule(ModuleConfig{Cipher: first}).RegisterServices(newModuleRegistrar())
    NewModule(ModuleConfig{Cipher: second}).RegisterServices(newModuleRegistrar())

    resolved, resolveErr := cipherByName(defaultCipherName)
    if nil != resolveErr || second != resolved {
        t.Fatalf("expected the second registration's cipher: %v %v", resolved, resolveErr)
    }
}

func TestModule_AContextWithoutADatabaseInstallsItsCipherAndRegistersNoCommand(t *testing.T) {
    preserveRegistries(t)
    installCipher(t, "crm", newFakeCipher())
    cipher := newFakeCipher()
    module := NewModule(ModuleConfig{Contexts: []CommandContextConfig{{Name: "crm", Cipher: cipher}}})

    module.RegisterServices(newModuleRegistrar())

    resolved, resolveErr := cipherByName("crm")
    if nil != resolveErr || cipher != resolved {
        t.Fatalf("expected the context's cipher under its name: %v %v", resolved, resolveErr)
    }

    if commands := module.cliCommands(newFakeKernel()); nil != commands {
        t.Fatalf("expected no command for a context without a database, got %d", len(commands))
    }
}

func TestModule_ASecondRegistrationReplacesTheWholeCipherAndBindingTables(t *testing.T) {
    preserveRegistries(t)

    first := newFakeCipher()
    NewModule(ModuleConfig{
        Cipher:       first,
        Contexts:     []CommandContextConfig{{Name: "test-crm", Cipher: newFakeCipher()}},
        SealBindings: []SealBindingConfig{{Reference: crmIbanBinding{}}, {Reference: defaultSecretBinding{}}},
    }).RegisterServices(newModuleRegistrar())

    crmCipher := newFakeCipher()
    NewModule(ModuleConfig{
        Contexts:     []CommandContextConfig{{Name: "test-crm", Cipher: crmCipher}},
        SealBindings: []SealBindingConfig{{Reference: crmEmailBinding{}}},
    }).RegisterServices(newModuleRegistrar())

    if _, defaultErr := cipherByName(defaultCipherName); nil == defaultErr {
        t.Fatalf("expected the earlier registration's default cipher gone")
    }

    if resolved, resolveErr := cipherByName("test-crm"); nil != resolveErr || crmCipher != resolved {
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
    previous := newFakeCipher()
    installCipher(t, "crm", previous)

    assertPanics(t, func() {
        NewModule(ModuleConfig{
            Contexts: []CommandContextConfig{
                {Name: "crm", Cipher: newFakeCipher()},
                {Name: "", Cipher: newFakeCipher()},
            },
        }).RegisterServices(newModuleRegistrar())
    })

    resolved, resolveErr := cipherByName("crm")
    if nil != resolveErr || previous != resolved {
        t.Fatalf("expected the refused registration to leave the entry as it was: %v %v", resolved, resolveErr)
    }
}

func TestModule_RegisterCliCommandsExposesEncryptDatabaseCommand(t *testing.T) {
    cipher := NewCipher(NewStaticKeyProvider(KeyRing{CurrentKeyId: "v1", Keys: map[string][]byte{"v1": newKey(1)}}), CipherConfig{})

    commands := NewModule(ModuleConfig{Database: newMysqlDatabase(), Cipher: cipher}).cliCommands(newFakeKernel())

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
        Cipher:   newFakeCipher(),
        Contexts: []CommandContextConfig{
            {Name: "platform", Database: database, Cipher: newFakeCipher()},
            {Name: "payment", Database: database, Cipher: newFakeCipher()},
        },
    })

    commands := module.cliCommands(newFakeKernel())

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
            Contexts: []CommandContextConfig{{Name: "", Database: database, Cipher: newFakeCipher()}},
        }).cliCommands(newFakeKernel())
    })

    assertPanics(t, func() {
        NewModule(ModuleConfig{
            Contexts: []CommandContextConfig{{Name: "payment"}},
        }).cliCommands(newFakeKernel())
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

func TestModule_RegisterCliCommandsDoesNotInvokeDatabaseFactory(t *testing.T) {
    database := newMysqlDatabase()

    factoryCalls := 0
    module := NewModule(ModuleConfig{
        Cipher: newFakeCipher(),
        DatabaseFactory: func(runtimeInstance containercontract.Runtime) (*bun.DB, error) {
            if nil == runtimeInstance {
                t.Errorf("expected the run's runtime, got nil")
            }

            factoryCalls++

            return database, nil
        },
    })

    commands := module.cliCommands(newFakeKernel())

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
                Cipher: newFakeCipher(),
                DatabaseFactory: func(runtimeInstance containercontract.Runtime) (*bun.DB, error) {
                    factoryCalls++

                    return database, nil
                },
            },
        },
    })

    commands := module.cliCommands(newFakeKernel())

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
            Cipher:   newFakeCipher(),
            DatabaseFactory: func(runtimeInstance containercontract.Runtime) (*bun.DB, error) {
                return newMysqlDatabase(), nil
            },
        }).cliCommands(newFakeKernel())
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
                Cipher:   newFakeCipher(),
                DatabaseFactory: func(runtimeInstance containercontract.Runtime) (*bun.DB, error) {
                    return newMysqlDatabase(), nil
                },
            },
        },
    }).cliCommands(newFakeKernel())
}

func TestModule_CommandRunSurfacesDatabaseFactoryError(t *testing.T) {
    module := NewModule(ModuleConfig{
        Cipher: newFakeCipher(),
        DatabaseFactory: func(runtimeInstance containercontract.Runtime) (*bun.DB, error) {
            return nil, errFactory
        },
    })

    commands := module.cliCommands(newFakeKernel())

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
                Cipher: newFakeCipher(),
                DatabaseFactory: func(runtimeInstance containercontract.Runtime) (*bun.DB, error) {
                    return nil, errFactory
                },
            },
        },
    })

    commands := module.cliCommands(newFakeKernel())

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
        }).cliCommands(newFakeKernel())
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
        Cipher: newFakeCipher(),
        DatabaseFactory: func(runtimeInstance containercontract.Runtime) (*bun.DB, error) {
            observed <- runtimeInstance.Context().Value(factoryContextKey{})
            observedRuntime <- runtimeInstance

            return newMysqlDatabase(), nil
        },
    })

    commands := module.cliCommands(newFakeKernel())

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
    return "test-crm"
}

func (instance labelBinding) SealBinding() string {
    return instance.label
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
    return "test-crm"
}

func (instance badLabelBinding) SealBinding() string {
    return "users"
}

type secondCompartmentIbanBinding struct{}

func (instance secondCompartmentIbanBinding) CipherName() string {
    return "test-crm2"
}

func (instance secondCompartmentIbanBinding) SealBinding() string {
    return "customer.iban"
}

type sameLabelBinding struct{}

func (instance sameLabelBinding) CipherName() string {
    return "test-crm"
}

func (instance sameLabelBinding) SealBinding() string {
    return "customer.iban"
}

func withDefaultCipher(config ModuleConfig) ModuleConfig {
    config.Cipher = NewCipher(NewStaticKeyProvider(KeyRing{CurrentKeyId: "v1", Keys: map[string][]byte{"v1": newKey(1)}}), CipherConfig{})

    return config
}

func newBindingModuleConfig(bindings ...SealBindingConfig) ModuleConfig {
    return ModuleConfig{
        Contexts:     []CommandContextConfig{{Name: "test-crm", Cipher: NewCipher(NewStaticKeyProvider(KeyRing{CurrentKeyId: "crm-v1", Keys: map[string][]byte{"crm-v1": newKey(11)}}), CipherConfig{})}},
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
    oneCipherTwoNames.Contexts = append(oneCipherTwoNames.Contexts, CommandContextConfig{Name: "test-crm2", Cipher: oneCipherTwoNames.Contexts[0].Cipher})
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
    previous := newFakeCipher()
    installCipher(t, "test-crm", previous)

    recoverRefusalContext(t, func() {
        NewModule(newBindingModuleConfig(SealBindingConfig{Reference: crmIbanBinding{}}, SealBindingConfig{Reference: badLabelBinding{}})).RegisterServices(newModuleRegistrar())
    })

    if resolved, _ := cipherByName("test-crm"); previous != resolved {
        t.Fatalf("expected the cipher table left as it was")
    }

    if _, declared := sealBindingOf(reflect.TypeOf(crmIbanBinding{})); true == declared {
        t.Fatalf("expected no binding installed")
    }
}

func TestModule_ALaterRegistrationReplacesABinding(t *testing.T) {
    preserveRegistries(t)
    installCipher(t, "test-crm", newFakeCipher())
    installSealBinding(t, crmIbanBinding{}, false)

    NewModule(newBindingModuleConfig(SealBindingConfig{Reference: crmIbanBinding{}})).RegisterServices(newModuleRegistrar())

    if binding, declared := sealBindingOf(reflect.TypeOf(crmIbanBinding{})); false == declared || false == binding.refuseUnbound || "customer.iban" != binding.label {
        t.Fatalf("expected the later registration's binding, got %+v (declared %v)", binding, declared)
    }
}

func TestSealBindingConfig_UnboundAdmittedIsTheDoorOfTheRefusal(t *testing.T) {
    preserveRegistries(t)
    installCipher(t, "test-crm", newFakeCipher())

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
    config.Contexts = append(config.Contexts, CommandContextConfig{Name: "test-crm2", Cipher: NewCipher(NewStaticKeyProvider(KeyRing{CurrentKeyId: "crm2-v1", Keys: map[string][]byte{"crm2-v1": newKey(13)}}), CipherConfig{})})

    installCipher(t, "test-crm", newFakeCipher())
    installCipher(t, "test-crm2", newFakeCipher())
    installSealBinding(t, crmIbanBinding{}, false)
    installSealBinding(t, secondCompartmentIbanBinding{}, false)

    NewModule(config).RegisterServices(newModuleRegistrar())
}

func TestModule_HandsEachCommandTheBindingsOfItsCompartment(t *testing.T) {
    database := newMysqlDatabase()

    module := NewModule(ModuleConfig{
        Database: database,
        Cipher:   newFakeCipher(),
        Contexts: []CommandContextConfig{
            {Name: "test-crm", Database: database, Cipher: newFakeCipher()},
        },
        SealBindings: []SealBindingConfig{
            {Reference: defaultSecretBinding{}},
            {Reference: crmIbanBinding{}},
            {Reference: crmEmailBinding{}, UnboundAdmitted: true},
        },
    })

    labelsByCommand := make(map[string][]string)
    for _, command := range module.cliCommands(newFakeKernel()) {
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

    if "[customer.email customer.iban]" != fmt.Sprint(labelsByCommand["melody:encrypt:database:test-crm"]) {
        t.Fatalf("expected the crm command handed its own bindings, got %v", labelsByCommand)
    }

    if false != labelsByCommandUnboundAdmitted(module, "melody:encrypt:database:test-crm", "customer.iban") || true != labelsByCommandUnboundAdmitted(module, "melody:encrypt:database:test-crm", "customer.email") {
        t.Fatal("expected the crm command to carry each declaration's door as declared")
    }
}

func labelsByCommandUnboundAdmitted(module *Module, commandName string, label string) bool {
    for _, command := range module.cliCommands(newFakeKernel()) {
        if commandName == command.Name() {
            return command.(*EncryptDatabaseCommand).sealBindingsByLabel[label].UnboundAdmitted
        }
    }

    return false
}

func TestModule_AFactoryAnsweringNoDatabaseIsRefused(t *testing.T) {
    module := NewModule(ModuleConfig{
        Cipher: newFakeCipher(),
        DatabaseFactory: func(runtimeInstance containercontract.Runtime) (*bun.DB, error) {
            return nil, nil
        },
    })

    command, isCommand := module.cliCommands(newFakeKernel())[0].(*EncryptDatabaseCommand)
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
        "the default cipher in production":  {config: ModuleConfig{Cipher: newFakeCipher()}, kernel: &fakeKernel{environment: melodyconfig.EnvironmentProduction}, field: "ModuleConfig.Cipher"},
        "the default cipher in test":        {config: ModuleConfig{Cipher: newFakeCipher()}, kernel: &fakeKernel{environment: "test"}, field: "ModuleConfig.Cipher"},
        "the default cipher with no kernel": {config: ModuleConfig{Cipher: newFakeCipher()}, kernel: nil, field: "ModuleConfig.Cipher"},
        "a typed nil kernel":                {config: ModuleConfig{Cipher: newFakeCipher()}, kernel: (*fakeKernel)(nil), field: "ModuleConfig.Cipher"},
        "a context's cipher in production":  {config: ModuleConfig{Contexts: []CommandContextConfig{{Name: "billing", Cipher: newFakeCipher()}}}, kernel: &fakeKernel{environment: melodyconfig.EnvironmentProduction}, field: "CommandContextConfig.Cipher"},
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

            NewModule(testCase.config).cliCommands(testCase.kernel)
        }()
    }
}

func TestModule_AdmitsTheFakeCipherInTheDevelopmentEnvironmentAndARealCipherAnywhere(t *testing.T) {
    NewModule(ModuleConfig{Cipher: newFakeCipher(), Contexts: []CommandContextConfig{{Name: "billing", Cipher: newFakeCipher()}}}).cliCommands(newFakeKernel())

    NewModule(ModuleConfig{Cipher: newCrmCipher(t)}).cliCommands(&fakeKernel{environment: melodyconfig.EnvironmentProduction})
}

func TestModule_RefusesADecoratedFakeCipherOutsideDevelopment(t *testing.T) {
    defer func() {
        recovered := recover()
        if nil == recovered || false == strings.Contains(fmt.Sprint(recovered), "fake cipher") {
            t.Fatalf("expected the decorated fake refused outside development, got %v", recovered)
        }
    }()

    NewModule(ModuleConfig{Cipher: &unwrappingCipher{inner: newFakeCipher()}}).refuseFakeCipherOutsideDevelopment("")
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

        NewModule(ModuleConfig{Cipher: newFakeCipher()}).RegisterServices(configuredModuleRegistrar{moduleRegistrar: newModuleRegistrar(), environment: melodyconfig.EnvironmentProduction})
    }()

    if installed, _ := cipherByName(defaultCipherName); nil != installed {
        t.Fatalf("expected nothing installed after the refusal, got %T", installed)
    }

    NewModule(ModuleConfig{Cipher: newFakeCipher()}).RegisterServices(configuredModuleRegistrar{moduleRegistrar: newModuleRegistrar(), environment: melodyconfig.EnvironmentDevelopment})

    if installed, _ := cipherByName(defaultCipherName); false == isFakeCipher(installed) {
        t.Fatalf("expected the fake installed in development, got %T", installed)
    }
}

func TestModule_ALateFakeCipherRefusalWithdrawsTheCiphersItsRegisterServicesInstalled(t *testing.T) {
    preserveRegistries(t)

    module := NewModule(ModuleConfig{Cipher: newFakeCipher()})
    module.RegisterServices(newModuleRegistrar())

    func() {
        defer func() {
            if recovered := recover(); nil == recovered {
                t.Fatal("expected the fake refused at RegisterCliCommands")
            }
        }()

        module.cliCommands(&fakeKernel{environment: melodyconfig.EnvironmentProduction})
    }()

    if installed, _ := cipherByName(defaultCipherName); nil != installed {
        t.Fatalf("expected the recovered refusal to leave no cipher installed, got %T", installed)
    }
}

func newFactoryTestCipher() Cipher {
    return NewCipher(NewStaticKeyProvider(KeyRing{CurrentKeyId: "v1", Keys: map[string][]byte{"v1": newKey(7)}}), CipherConfig{})
}

func resolveServiceCipher(t *testing.T, registrar moduleRegistrar) (Cipher, error) {
    t.Helper()

    return container.FromResolver[Cipher](t.Context(), registrar.Container, ServiceCipher)
}

func TestModule_RefusesACipherAndACipherFactoryBoth(t *testing.T) {
    preserveRegistries(t)

    refusalContext := recoverRefusalContext(t, func() {
        NewModule(ModuleConfig{Cipher: newFakeCipher(), CipherFactory: func(containercontract.Runtime) (Cipher, error) { return newFakeCipher(), nil }}).RegisterServices(newModuleRegistrar())
    })

    if false == reflect.DeepEqual([]string{"ModuleConfig.Cipher", "ModuleConfig.CipherFactory"}, refusalContext["fields"]) {
        t.Fatalf("expected the refusal to name both fields, got %v", refusalContext)
    }
}

func TestModule_ACipherFactoryBuildsTheDefaultCipherWhenServiceCipherIsBuiltAndInstallsItThen(t *testing.T) {
    preserveRegistries(t)
    replaceRegistries(map[string]Cipher{}, map[reflect.Type]sealBinding{})

    cipher := newFactoryTestCipher()
    var handedRuntime containercontract.Runtime
    calls := 0
    registrar := newModuleRegistrar()

    NewModule(ModuleConfig{CipherFactory: func(runtimeInstance containercontract.Runtime) (Cipher, error) {
        calls++
        handedRuntime = runtimeInstance

        return cipher, nil
    }}).RegisterServices(registrar)

    if 0 != calls {
        t.Fatalf("expected the factory not called at RegisterServices, called %d times", calls)
    }

    if _, notYetErr := cipherByName(defaultCipherName); nil == notYetErr {
        t.Fatalf("expected no default cipher before the boot built it")
    }

    builtAtBoot := registrar.Container.(interface {
        BuiltAtBootRegistrations() []containercontract.BuiltAtBootRegistration
    }).BuiltAtBootRegistrations()
    if 1 != len(builtAtBoot) || ServiceCipher != builtAtBoot[0].ServiceName || containercontract.BootFailureFailsBoot != builtAtBoot[0].BootFailure {
        t.Fatalf("expected ServiceCipher built at boot and failing it, got %+v", builtAtBoot)
    }

    resolved, resolveErr := resolveServiceCipher(t, registrar)
    if nil != resolveErr || cipher != resolved || 1 != calls || nil == handedRuntime {
        t.Fatalf("expected the factory's cipher under ServiceCipher, built once under a runtime: %v %v calls %d runtime %v", resolved, resolveErr, calls, handedRuntime)
    }

    installed, installedErr := cipherByName(defaultCipherName)
    if nil != installedErr || cipher != installed {
        t.Fatalf("expected the factory's cipher installed as the default: %v %v", installed, installedErr)
    }
}

func TestModule_ACipherFactoryFailureOrNoCipherFailsTheBuildNamingTheFieldAndInstallsNothing(t *testing.T) {
    factoryErr := errors.New("key parameter unreadable")

    for name, testCase := range map[string]struct {
        factory  func(containercontract.Runtime) (Cipher, error)
        message  string
        causedBy error
    }{
        "an error":    {factory: func(containercontract.Runtime) (Cipher, error) { return nil, factoryErr }, message: "cipher factory failed", causedBy: factoryErr},
        "no cipher":   {factory: func(containercontract.Runtime) (Cipher, error) { return nil, nil }, message: "returned no cipher"},
        "a typed nil": {factory: func(containercontract.Runtime) (Cipher, error) { return (*aes256Cipher)(nil), nil }, message: "returned no cipher"},
    } {
        t.Run(name, func(t *testing.T) {
            preserveRegistries(t)
            replaceRegistries(map[string]Cipher{}, map[reflect.Type]sealBinding{})
            registrar := newModuleRegistrar()

            NewModule(ModuleConfig{CipherFactory: testCase.factory}).RegisterServices(registrar)

            _, resolveErr := resolveServiceCipher(t, registrar)
            if nil == resolveErr || false == strings.Contains(resolveErr.Error()+causeChainText(resolveErr), testCase.message) || false == strings.Contains(causeChainText(resolveErr), "ModuleConfig.CipherFactory") {
                t.Fatalf("expected %q naming the field, got %v", testCase.message, resolveErr)
            }

            if nil != testCase.causedBy && false == errors.Is(resolveErr, testCase.causedBy) {
                t.Fatalf("expected the factory's error kept as the cause, got %v", resolveErr)
            }

            if installed, _ := cipherByName(defaultCipherName); nil != installed {
                t.Fatalf("expected nothing installed, got %T", installed)
            }
        })
    }
}

func TestModule_ACipherFactoryAnsweringTheFakeCipherFailsOutsideDevelopmentOnly(t *testing.T) {
    for environment, refused := range map[string]bool{melodyconfig.EnvironmentProduction: true, melodyconfig.EnvironmentDevelopment: false} {
        preserveRegistries(t)
        replaceRegistries(map[string]Cipher{}, map[reflect.Type]sealBinding{})
        registrar := configuredModuleRegistrar{moduleRegistrar: newModuleRegistrar(), environment: environment}

        NewModule(ModuleConfig{CipherFactory: func(containercontract.Runtime) (Cipher, error) { return newFakeCipher(), nil }}).RegisterServices(registrar)

        _, resolveErr := resolveServiceCipher(t, registrar.moduleRegistrar)
        if refused != (nil != resolveErr && strings.Contains(resolveErr.Error()+causeChainText(resolveErr), "fake cipher")) {
            t.Fatalf("%s: expected the fake refused %v, got %v", environment, refused, resolveErr)
        }
    }
}

func TestModule_ACipherFactorysSealBindingsAreCheckedAgainstTheCipherItBuilds(t *testing.T) {
    preserveRegistries(t)
    config := ModuleConfig{SealBindings: []SealBindingConfig{{Reference: defaultSecretBinding{}}}}

    config.CipherFactory = func(containercontract.Runtime) (Cipher, error) { return wrappedCipher{Cipher: newFactoryTestCipher()}, nil }
    refusedRegistrar := newModuleRegistrar()
    NewModule(config).RegisterServices(refusedRegistrar)

    if _, resolveErr := resolveServiceCipher(t, refusedRegistrar); nil == resolveErr || false == strings.Contains(resolveErr.Error()+causeChainText(resolveErr), "needs the package cipher") {
        t.Fatalf("expected a wrapped cipher refused for a bound column at the build, got %v", resolveErr)
    }

    cipher := newFactoryTestCipher()
    config.CipherFactory = func(containercontract.Runtime) (Cipher, error) { return cipher, nil }
    admittedRegistrar := newModuleRegistrar()
    NewModule(config).RegisterServices(admittedRegistrar)

    if resolved, resolveErr := resolveServiceCipher(t, admittedRegistrar); nil != resolveErr || cipher != resolved {
        t.Fatalf("expected the package cipher admitted for the bound column: %v %v", resolved, resolveErr)
    }

    if _, declared := sealBindingOf(reflect.TypeOf(defaultSecretBinding{})); false == declared {
        t.Fatalf("expected the binding installed at RegisterServices")
    }
}

func TestModule_ACipherFactoryInstallsNothingInTablesALaterRegistrationReplaced(t *testing.T) {
    preserveRegistries(t)
    registrar := newModuleRegistrar()

    NewModule(ModuleConfig{CipherFactory: func(containercontract.Runtime) (Cipher, error) { return newFactoryTestCipher(), nil }}).RegisterServices(registrar)

    later := newFakeCipher()
    NewModule(ModuleConfig{Cipher: later}).RegisterServices(newModuleRegistrar())

    if _, resolveErr := resolveServiceCipher(t, registrar); nil == resolveErr || false == strings.Contains(resolveErr.Error()+causeChainText(resolveErr), "replaced by a later registration") {
        t.Fatalf("expected the build refused once the tables were replaced, got %v", resolveErr)
    }

    if installed, _ := cipherByName(defaultCipherName); later != installed {
        t.Fatalf("expected the later registration's cipher kept, got %T", installed)
    }
}

func TestModule_TheCommandOfACipherFactoryRunsUnderTheCipherItsBootBuiltEvenOnceALaterRegistrationOwnsTheDefault(t *testing.T) {
    preserveRegistries(t)
    replaceRegistries(map[string]Cipher{}, map[reflect.Type]sealBinding{})

    for name, databaseConfig := range map[string]ModuleConfig{
        "a database":         {Database: newMysqlDatabase()},
        "a database factory": {DatabaseFactory: func(containercontract.Runtime) (*bun.DB, error) { return newMysqlDatabase(), nil }},
    } {
        cipher := newFactoryTestCipher()
        config := databaseConfig
        config.CipherFactory = func(containercontract.Runtime) (Cipher, error) { return cipher, nil }
        module := NewModule(config)
        registrar := newModuleRegistrar()
        module.RegisterServices(registrar)

        command := module.cliCommands(newFakeKernel())[0].(*EncryptDatabaseCommand)

        if _, earlyErr := command.resolveMigrator(testRuntimeUnder(t.Context())); nil == earlyErr {
            t.Fatalf("%s: expected the command refused before the boot built the cipher", name)
        }

        if _, resolveErr := resolveServiceCipher(t, registrar); nil != resolveErr {
            t.Fatalf("%s: unexpected build error: %v", name, resolveErr)
        }

        NewModule(ModuleConfig{Cipher: newFactoryTestCipher()}).RegisterServices(newModuleRegistrar())

        migrator, migratorErr := command.resolveMigrator(testRuntimeUnder(t.Context()))
        if nil != migratorErr || cipher != migrator.cipher {
            t.Fatalf("%s: expected the migrator under the boot's cipher: %v %v", name, migrator, migratorErr)
        }
    }
}

func causeChainText(err error) string {
    text := ""
    for current := err; nil != current; current = errors.Unwrap(current) {
        text += " " + current.Error()
        if refusal, isRefusal := current.(*exception.Error); true == isRefusal {
            for key, value := range refusal.Context() {
                text += " " + key + "=" + contextValueText(value)
            }
        }
    }

    return text
}

func contextValueText(value any) string {
    return fmt.Sprint(value)
}
