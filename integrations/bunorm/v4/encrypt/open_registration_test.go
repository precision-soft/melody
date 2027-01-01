package encrypt

import (
    "bytes"
    "context"
    "reflect"
    "strings"
    "testing"

    melodyconfig "github.com/precision-soft/melody/v4/config"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
)

func ringCipher(keyId string, fill byte) Cipher {
    return NewCipher(NewStaticKeyProvider(KeyRing{CurrentKeyId: keyId, Keys: map[string][]byte{keyId: bytes.Repeat([]byte{fill}, 32)}}), CipherConfig{})
}

func factoryOf(cipher Cipher) func(containercontract.Runtime) (Cipher, error) {
    return func(containercontract.Runtime) (Cipher, error) { return cipher, nil }
}

func preserveOpenRegistrations(t *testing.T) {
    t.Helper()
    preserveRegistries(t)

    cipherRegistryMutex.Lock()
    previous := openRegistrations
    openRegistrations = nil
    cipherRegistryMutex.Unlock()

    replaceRegistries(map[string]Cipher{}, map[reflect.Type]sealBinding{})

    t.Cleanup(func() {
        cipherRegistryMutex.Lock()
        openRegistrations = previous
        cipherRegistryMutex.Unlock()
    })
}

type bootedModule struct {
    module    *Module
    registrar configuredModuleRegistrar
}

func (instance bootedModule) close(t *testing.T) {
    t.Helper()

    if closeErr := instance.registrar.CloseWithContext(context.Background()); nil != closeErr {
        t.Fatal(closeErr)
    }
}

func registerIn(environment string, config ModuleConfig) bootedModule {
    booted := bootedModule{
        module:    NewModule(config),
        registrar: configuredModuleRegistrar{moduleRegistrar: newModuleRegistrar(), environment: environment},
    }
    booted.module.RegisterServices(booted.registrar)

    return booted
}

func (instance bootedModule) claim() {
    instance.module.cliCommands(&fakeKernel{serviceContainer: instance.registrar.Container, environment: instance.registrar.environment})
}

/* bootIn runs the module's hooks in the order of a boot, the build of ServiceCipher last */
func bootIn(environment string, config ModuleConfig) (bootedModule, error) {
    booted := registerIn(environment, config)
    booted.claim()

    if nil == config.Cipher && nil == config.CipherFactory {
        return booted, nil
    }

    _, buildErr := container.FromResolver[Cipher](context.Background(), booted.registrar.Container, ServiceCipher)

    return booted, buildErr
}

func refusedBoot(boot func() error) (text string) {
    defer func() {
        if recovered := recover(); nil != recovered {
            text = causeChainText(recovered.(error))
        }
    }()

    if bootErr := boot(); nil != bootErr {
        return causeChainText(bootErr)
    }

    return ""
}

func expectDefaultWritesUnder(t *testing.T, cipher Cipher) {
    t.Helper()

    stored, valueErr := EncryptedString("plain").Value()
    if nil != valueErr {
        t.Fatal(valueErr)
    }

    text, isText := stored.(string)
    if false == isText {
        text = string(stored.([]byte))
    }

    if opened, openErr := cipher.Decrypt(text); nil != openErr || "plain" != opened {
        t.Fatalf("expected the column written under the open application's key, got %q %v", opened, openErr)
    }
}

func TestModule_OneModuleInSeveralApplicationsClaimsForEach(t *testing.T) {
    for name, closeFirst := range map[string]bool{"one after the other": true, "at once": false} {
        for form, config := range map[string]ModuleConfig{"cipher": {Cipher: ringCipher("k1", 1)}, "factory": {CipherFactory: factoryOf(ringCipher("k1", 1))}} {
            t.Run(name+" with a "+form, func(t *testing.T) {
                preserveOpenRegistrations(t)
                module := NewModule(config)

                boot := func() bootedModule {
                    booted := bootedModule{module: module, registrar: configuredModuleRegistrar{moduleRegistrar: newModuleRegistrar(), environment: melodyconfig.EnvironmentProduction}}
                    module.RegisterServices(booted.registrar)
                    booted.claim()
                    if _, buildErr := container.FromResolver[Cipher](t.Context(), booted.registrar.Container, ServiceCipher); nil != buildErr {
                        t.Fatal(buildErr)
                    }

                    return booted
                }

                first := boot()
                if true == closeFirst {
                    first.close(t)
                    boot()
                } else {
                    boot()
                    first.close(t)
                }

                text := refusedBoot(func() error {
                    _, bootErr := bootIn(melodyconfig.EnvironmentProduction, ModuleConfig{Cipher: ringCipher("k1", 2)})

                    return bootErr
                })
                if false == strings.Contains(text, openApplicationRefusalText) {
                    t.Fatalf("expected another key refused while the second application is open, got %q", text)
                }
            })
        }
    }
}

func TestModule_AFactoryCipherBuiltBeforeTheClaimIsHeld(t *testing.T) {
    preserveOpenRegistrations(t)

    early := registerIn(melodyconfig.EnvironmentProduction, ModuleConfig{CipherFactory: factoryOf(ringCipher("k1", 1))})
    if _, buildErr := container.FromResolver[Cipher](t.Context(), early.registrar.Container, ServiceCipher); nil != buildErr {
        t.Fatal(buildErr)
    }
    early.claim()

    text := refusedBoot(func() error {
        _, bootErr := bootIn(melodyconfig.EnvironmentProduction, ModuleConfig{Cipher: ringCipher("k1", 2)})

        return bootErr
    })
    if false == strings.Contains(text, openApplicationRefusalText) {
        t.Fatalf("expected another key refused, got %q", text)
    }
}

func TestModule_ADevelopmentApplicationTakesNothingFromAnOpenProductionOne(t *testing.T) {
    preserveOpenRegistrations(t)
    first := ringCipher("k1", 1)

    if _, firstErr := bootIn(melodyconfig.EnvironmentProduction, ModuleConfig{Cipher: first}); nil != firstErr {
        t.Fatal(firstErr)
    }

    text := refusedBoot(func() error {
        _, bootErr := bootIn(melodyconfig.EnvironmentDevelopment, ModuleConfig{Cipher: ringCipher("k1", 2)})

        return bootErr
    })
    if false == strings.Contains(text, openApplicationRefusalText) {
        t.Fatalf("expected the development application refused, got %q", text)
    }

    expectDefaultWritesUnder(t, first)
}

const openApplicationRefusalText = "two applications open in one process"

func TestModule_ASecondApplicationUnderAnotherKeyIsRefusedWhileTheFirstIsOpen(t *testing.T) {
    first := ringCipher("k1", 1)

    for name, second := range map[string]ModuleConfig{
        "a cipher":                          {Cipher: ringCipher("k1", 2)},
        "a cipher under another key id":     {Cipher: ringCipher("k2", 2)},
        "a cipher factory":                  {CipherFactory: factoryOf(ringCipher("k1", 2))},
        "a compartment and no default":      {Contexts: []CommandContextConfig{{Name: "crm", Cipher: ringCipher("k1", 1)}}},
        "a provider of the application own": {Cipher: NewCipher(foreignKeyProvider{first.(*aes256Cipher).keys}, CipherConfig{})},
    } {
        for firstForm, firstConfig := range map[string]ModuleConfig{"cipher": {Cipher: first}, "factory": {CipherFactory: factoryOf(first)}} {
            t.Run(name+" after a "+firstForm, func(t *testing.T) {
                preserveOpenRegistrations(t)

                firstApplication, firstErr := bootIn(melodyconfig.EnvironmentProduction, firstConfig)
                if nil != firstErr {
                    t.Fatal(firstErr)
                }

                secondBoot := func() error {
                    _, bootErr := bootIn(melodyconfig.EnvironmentProduction, second)

                    return bootErr
                }

                if text := refusedBoot(secondBoot); false == strings.Contains(text, openApplicationRefusalText) {
                    t.Fatalf("expected the second application refused, got %q", text)
                }

                expectDefaultWritesUnder(t, first)

                firstApplication.close(t)

                if text := refusedBoot(secondBoot); "" != text {
                    t.Fatalf("expected the second application admitted once the first closed, got %q", text)
                }
            })
        }
    }
}

/* a provider melody cannot compare: it may answer another key later */
type foreignKeyProvider struct {
    KeyProvider
}

func TestModule_ASecondApplicationUnderTheSameKeysIsAdmittedAndNeitherLosesItsCipher(t *testing.T) {
    for name, second := range map[string]ModuleConfig{
        "a cipher":         {Cipher: ringCipher("k1", 1)},
        "a cipher factory": {CipherFactory: factoryOf(ringCipher("k1", 1))},
        "one more context": {Cipher: ringCipher("k1", 1), Contexts: []CommandContextConfig{{Name: "crm", Cipher: ringCipher("c1", 3)}}},
    } {
        t.Run(name, func(t *testing.T) {
            preserveOpenRegistrations(t)
            first := ringCipher("k1", 1)

            if _, firstErr := bootIn(melodyconfig.EnvironmentProduction, ModuleConfig{Cipher: first}); nil != firstErr {
                t.Fatal(firstErr)
            }

            secondApplication, secondErr := bootIn(melodyconfig.EnvironmentProduction, second)
            if nil != secondErr {
                t.Fatal(secondErr)
            }

            expectDefaultWritesUnder(t, first)
            secondApplication.close(t)
            expectDefaultWritesUnder(t, first)
        })
    }
}

func TestModule_ABootRefusedBeforeItsCommandsHoldsNoCipherAgainstTheNext(t *testing.T) {
    preserveOpenRegistrations(t)

    registerIn(melodyconfig.EnvironmentProduction, ModuleConfig{Cipher: ringCipher("k1", 1)})

    next := ringCipher("k1", 2)
    if _, nextErr := bootIn(melodyconfig.EnvironmentProduction, ModuleConfig{Cipher: next}); nil != nextErr {
        t.Fatal(nextErr)
    }

    expectDefaultWritesUnder(t, next)
}

func TestModule_AnApplicationWhoseTablesAnotherReplacedDuringItsBootIsRefused(t *testing.T) {
    preserveOpenRegistrations(t)

    slower := registerIn(melodyconfig.EnvironmentProduction, ModuleConfig{Cipher: ringCipher("k1", 1)})

    faster := ringCipher("k1", 2)
    if _, fasterErr := bootIn(melodyconfig.EnvironmentProduction, ModuleConfig{Cipher: faster}); nil != fasterErr {
        t.Fatal(fasterErr)
    }

    if text := refusedBoot(func() error { slower.claim(); return nil }); false == strings.Contains(text, openApplicationRefusalText) {
        t.Fatalf("expected the slower boot refused, got %q", text)
    }

    expectDefaultWritesUnder(t, faster)
}

func TestModule_ASecondApplicationThatDropsABindingIsRefusedNamingTheMarker(t *testing.T) {
    preserveOpenRegistrations(t)
    cipher := ringCipher("k1", 1)

    if _, firstErr := bootIn(melodyconfig.EnvironmentProduction, ModuleConfig{Cipher: cipher, SealBindings: []SealBindingConfig{{Reference: defaultSecretBinding{}}}}); nil != firstErr {
        t.Fatal(firstErr)
    }

    for name, bindings := range map[string][]SealBindingConfig{
        "dropped":        nil,
        "admits unbound": {{Reference: defaultSecretBinding{}, UnboundAdmitted: true}},
    } {
        text := refusedBoot(func() error {
            _, bootErr := bootIn(melodyconfig.EnvironmentProduction, ModuleConfig{Cipher: cipher, SealBindings: bindings})

            return bootErr
        })

        if false == strings.Contains(text, openApplicationRefusalText) || false == strings.Contains(text, "marker=") {
            t.Fatalf("%s: expected the refusal to name the marker, got %q", name, text)
        }
    }
}

func TestModule_InDevelopmentALaterApplicationStillReplacesTheCipher(t *testing.T) {
    preserveOpenRegistrations(t)

    if _, firstErr := bootIn(melodyconfig.EnvironmentDevelopment, ModuleConfig{Cipher: ringCipher("k1", 1)}); nil != firstErr {
        t.Fatal(firstErr)
    }

    second := ringCipher("k1", 2)
    if _, secondErr := bootIn(melodyconfig.EnvironmentDevelopment, ModuleConfig{Cipher: second}); nil != secondErr {
        t.Fatal(secondErr)
    }

    expectDefaultWritesUnder(t, second)
}

/* closingWriter boots the next application from its own close, while its application's teardown still runs */
type closingWriter struct {
    onClose func()
}

func (instance *closingWriter) CloseWithContext(context.Context) error {
    instance.onClose()

    return nil
}

func TestModule_AnApplicationIsOpenUntilItsTeardownEnds(t *testing.T) {
    preserveOpenRegistrations(t)

    first, firstErr := bootIn(melodyconfig.EnvironmentProduction, ModuleConfig{Cipher: ringCipher("k1", 1)})
    if nil != firstErr {
        t.Fatal(firstErr)
    }

    text := "the service did not close"
    first.registrar.MustRegister("closing.writer", func(containercontract.Resolver) (*closingWriter, error) {
        return &closingWriter{onClose: func() {
            text = refusedBoot(func() error {
                _, bootErr := bootIn(melodyconfig.EnvironmentProduction, ModuleConfig{Cipher: ringCipher("k1", 2)})

                return bootErr
            })
        }}, nil
    }, containercontract.RegisterOptions{})
    if _, buildErr := container.FromResolver[*closingWriter](t.Context(), first.registrar.Container, "closing.writer"); nil != buildErr {
        t.Fatal(buildErr)
    }

    first.close(t)

    if false == strings.Contains(text, openApplicationRefusalText) {
        t.Fatalf("expected the next application refused during the teardown, got %q", text)
    }
}
