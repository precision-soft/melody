package config

import (
    "context"
    "fmt"
    "strings"
    "testing"

    melodyencrypt "github.com/precision-soft/melody/integrations/bunorm/v4/encrypt"
    melodyconfig "github.com/precision-soft/melody/v4/config"
    melodyconfigcontract "github.com/precision-soft/melody/v4/config/contract"
    melodycontainer "github.com/precision-soft/melody/v4/container"
    melodycontainercontract "github.com/precision-soft/melody/v4/container/contract"
    melodyruntime "github.com/precision-soft/melody/v4/container/runtime"
    melodyexception "github.com/precision-soft/melody/v4/exception"
    bun "github.com/uptrace/bun"
)

func TestEncryptKeys_ReadsEveryListedKeyAndTheCurrentOne(t *testing.T) {
    currentKeyId, keysById := encryptKeys("example-2026:melody-example-cipher-key-32byte, example-2027:a:key-with-a-colon-in-it-32bytes!", "example-2027", true)

    if "example-2027" != currentKeyId || 2 != len(keysById) {
        t.Fatalf("expected two keys and example-2027 current, got %q over %d keys", currentKeyId, len(keysById))
    }

    if "melody-example-cipher-key-32byte" != string(keysById["example-2026"]) || "a:key-with-a-colon-in-it-32bytes!" != string(keysById["example-2027"]) {
        t.Fatalf("expected each key read after the first colon of its entry, got %q", keysById)
    }
}

func TestEncryptKeys_FallsBackToTheDevelopmentKeyWithoutAListInDevelopmentOnly(t *testing.T) {
    currentKeyId, keysById := encryptKeys("  ", "ignored", true)

    if encryptDevelopmentKeyId != currentKeyId || 1 != len(keysById) || encryptDevelopmentKey != string(keysById[encryptDevelopmentKeyId]) {
        t.Fatalf("expected the development key alone, got %q over %q", currentKeyId, keysById)
    }

    refusal := recoveredRefusal(t, func() { encryptKeys("  ", "ignored", false) })
    if nil == refusal || false == strings.Contains(refusal.Error(), environmentKeyEncryptKeys+" is required outside development") {
        t.Fatalf("expected a blank list refused outside development, got %v", refusal)
    }
}

func TestEncryptKeys_RefusesACommittedKeyOutsideDevelopment(t *testing.T) {
    for _, rawKeyList := range []string{
        "example-2026:" + encryptDevelopmentKey,
        "own-1:an-operator-chosen-key-of-32-bytes,example-2027:" + encryptDevelopmentRotationKey,
    } {
        refusal := recoveredRefusal(t, func() { encryptKeys(rawKeyList, "example-2026", false) })
        if nil == refusal || false == strings.Contains(refusal.Error(), "holds the development value") {
            t.Fatalf("%q: expected the committed key refused outside development, got %v", rawKeyList, refusal)
        }

        logged := fmt.Sprintf("%v", melodyexception.LogContext(refusal, melodyexception.LogContextOptions{}))
        if true == strings.Contains(refusal.Error(), "cipher-key") || true == strings.Contains(logged, "cipher-key") {
            t.Fatalf("%q: the refusal names the key: %v %v", rawKeyList, refusal, logged)
        }

        if false == strings.Contains(logged, "keyId:") || false == strings.Contains(logged, "environmentKey:"+environmentKeyEncryptKeys) {
            t.Fatalf("%q: expected the refusal to name the key id and the environment key, got %v", rawKeyList, logged)
        }
    }

    if _, keysById := encryptKeys("own-1:an-operator-chosen-key-of-32-bytes", "own-1", false); 1 != len(keysById) {
        t.Fatalf("expected a key of its own to boot outside development, got %q", keysById)
    }

    if _, keysById := encryptKeys("example-2026:"+encryptDevelopmentKey, "example-2026", true); 1 != len(keysById) {
        t.Fatalf("expected development to keep the committed key, got %q", keysById)
    }
}

func TestEncryptKeys_AnEntryWithoutTheSeparatorIsRefusedWithoutItsText(t *testing.T) {
    for _, rawKeyList := range []string{encryptDevelopmentKey, "id:k," + encryptDevelopmentKey} {
        refusal := recoveredRefusal(t, func() { encryptKeys(rawKeyList, "id", true) })
        if nil == refusal {
            t.Fatalf("%q: expected the list refused", rawKeyList)
        }

        logged := fmt.Sprintf("%v", melodyexception.LogContext(refusal, melodyexception.LogContextOptions{}))
        if true == strings.Contains(logged, encryptDevelopmentKey) || true == strings.Contains(logged, "keyId") {
            t.Fatalf("%q: expected the refusal to carry the position alone, got %v", rawKeyList, logged)
        }
    }

    refusal := recoveredRefusal(t, func() { encryptKeys("example-2026:", "example-2026", true) })
    if nil == refusal || false == strings.Contains(fmt.Sprintf("%v", melodyexception.LogContext(refusal, melodyexception.LogContextOptions{})), "keyId:example-2026") {
        t.Fatalf("expected an entry with its separator to name its id, got %v", refusal)
    }
}

func TestEncryptKeys_RefusesAMalformedListNamingTheEntryAndNeverTheKey(t *testing.T) {
    for _, rawKeyList := range []string{"example-2026", "example-2026:", ":melody-example-cipher-key-32byte", "a:melody-example-cipher-key-32byte,a:melody-example-cipher-key-32byte", "melody-example-cipher-key-32byte", "id:k,melody-example-cipher-key-32byte"} {
        func() {
            defer func() {
                recovered := recover()
                if nil == recovered {
                    t.Fatalf("%q: expected the list refused", rawKeyList)
                }

                refusal, isError := recovered.(error)
                if false == isError {
                    t.Fatalf("%q: expected an error, got %v", rawKeyList, recovered)
                }

                logged := fmt.Sprintf("%v", melodyexception.LogContext(refusal, melodyexception.LogContextOptions{}))
                if true == strings.Contains(refusal.Error(), "cipher-key") || true == strings.Contains(logged, "cipher-key") {
                    t.Fatalf("%q: the refusal names the key: %v %v", rawKeyList, refusal, logged)
                }
            }()

            encryptKeys(rawKeyList, "example-2026", true)
        }()
    }
}

func TestEncryptDatabaseFactory_ResolvesTheSharedDatabaseThroughTheRunsScope(t *testing.T) {
    database := &bun.DB{}
    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    melodycontainer.MustRegister(containerInstance, serviceDatabase, func(resolver melodycontainercontract.Resolver) (*bun.DB, error) {
        return database, nil
    }, melodycontainer.RegisterOptions{TypeRegistrationDisabled: true, Closer: melodycontainer.NewCloser(func(closeContext context.Context, value *bun.DB) error {
        return nil
    })})

    resolved, resolveErr := (&Module{}).encryptDatabaseFactory(melodyruntime.NewRun(context.Background(), containerInstance.NewScope()))
    if nil != resolveErr || database != resolved {
        t.Fatalf("expected the shared database, got %v and %v", resolved, resolveErr)
    }
}

func runtimeOverConfiguration(configuration melodyconfigcontract.Configuration) melodycontainercontract.Runtime {
    containerInstance := melodycontainer.NewContainer(melodycontainer.ContainerConfig{})
    melodycontainer.MustRegister(containerInstance, melodyconfig.ServiceConfig, func(resolver melodycontainercontract.Resolver) (melodyconfigcontract.Configuration, error) {
        return configuration, nil
    }, melodycontainer.RegisterOptions{})

    return melodyruntime.NewRun(context.Background(), containerInstance.NewScope())
}

func TestEncryptCipherFactory_BuildsTheCipherOverTheKeysTheConfigurationHolds(t *testing.T) {
    moduleInstance := moduleWithEnvironment(t, map[string]string{
        melodyconfig.EnvironmentNameKey: melodyconfig.EnvironmentProduction,
        environmentKeyEncryptKeys:       "old:production-cipher-key-0001-xxxxx,new:production-cipher-key-0002-xxxxx",
        environmentKeyEncryptCurrentKey: "new",
    })

    cipher, cipherErr := moduleInstance.encryptCipherFactory(runtimeOverConfiguration(moduleInstance.configuration))
    if nil != cipherErr {
        t.Fatalf("expected the cipher built, got %v", cipherErr)
    }

    sealed, sealErr := cipher.Encrypt("a secret", melodyencrypt.EncryptOptions{})
    opened, openErr := cipher.Decrypt(sealed)
    if nil != sealErr || nil != openErr || "a secret" != opened || false == strings.Contains(sealed, "new") {
        t.Fatalf("expected a round trip under the current key new, got %q %q %v %v", sealed, opened, sealErr, openErr)
    }
}

func TestEncryptCipherFactory_RefusesTheDevelopmentKeyOutsideDevelopment(t *testing.T) {
    moduleInstance := moduleWithEnvironment(t, map[string]string{
        melodyconfig.EnvironmentNameKey: melodyconfig.EnvironmentProduction,
        environmentKeyEncryptKeys:       encryptDevelopmentKeyId + ":" + encryptDevelopmentKey,
        environmentKeyEncryptCurrentKey: encryptDevelopmentKeyId,
    })

    refusal := recoveredRefusal(t, func() {
        _, _ = moduleInstance.encryptCipherFactory(runtimeOverConfiguration(moduleInstance.configuration))
    })
    if nil == refusal {
        t.Fatal("expected the committed development key refused outside development")
    }
}
