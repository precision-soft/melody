package encrypt_test

import (
    "bytes"
    "context"
    "errors"
    "os"
    "path/filepath"
    "strings"
    "testing"
    "testing/fstest"

    "github.com/precision-soft/melody/integrations/bunorm/v4/encrypt"
    "github.com/precision-soft/melody/integrations/bunorm/v4/encrypt/encrypttest"
    "github.com/precision-soft/melody/v4/application"
    applicationcontract "github.com/precision-soft/melody/v4/application/contract"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
)

type refusingModule struct{}

func (instance refusingModule) Name() string { return "app.refusing" }

func (instance refusingModule) Description() string { return "refuses the boot midway" }

func (instance refusingModule) RegisterScopedServices(registrar applicationcontract.ScopedServiceRegistrar) {
    panic(errors.New("refused midway"))
}

const productionEnvironment = "MELODY_ENV=prod\n"

func productionProcess(t *testing.T) {
    t.Helper()

    /* restores the process-wide tables once every application of the test closed */
    encrypttest.Install(t, encrypt.ModuleConfig{Cipher: cipherUnder(9)})

    directory := t.TempDir()
    if writeErr := os.WriteFile(filepath.Join(directory, ".env"), []byte(productionEnvironment), 0o600); nil != writeErr {
        t.Fatal(writeErr)
    }
    t.Chdir(directory)

    /* the test binary's own flags would read as a cli command, and the http handler is asked of an http process */
    arguments := os.Args
    os.Args = os.Args[:1]
    t.Cleanup(func() { os.Args = arguments })
}

func newEncryptingApplication(t *testing.T, cipher encrypt.Cipher, byFactory bool) *application.Application {
    t.Helper()

    config := encrypt.ModuleConfig{Cipher: cipher}
    if true == byFactory {
        config = encrypt.ModuleConfig{CipherFactory: func(containercontract.Runtime) (encrypt.Cipher, error) { return cipher, nil }}
    }

    instance := application.NewApplication(context.Background(), application.ApplicationConfig{
        WeakSecretAdmitted: true,
        /* read under the melody_env_embedded tag, the .env of productionProcess without it */
        EnvironmentFiles: fstest.MapFS{".env": &fstest.MapFile{Data: []byte(productionEnvironment)}},
        /* asked under the melody_static_embedded tag */
        PublicFiles: fstest.MapFS{"public/index.html": &fstest.MapFile{}},
    })
    instance.RegisterModule(encrypt.NewModule(config))
    t.Cleanup(func() { _ = instance.CloseWithContext(context.Background()) })

    return instance
}

func cipherUnder(fill byte) encrypt.Cipher {
    return encrypt.NewCipher(encrypt.NewStaticKeyProvider(encrypt.KeyRing{CurrentKeyId: "k1", Keys: map[string][]byte{"k1": bytes.Repeat([]byte{fill}, 32)}}), encrypt.CipherConfig{})
}

func expectColumnUnder(t *testing.T, cipher encrypt.Cipher) {
    t.Helper()

    stored, valueErr := encrypt.EncryptedString("plain").Value()
    if nil != valueErr {
        t.Fatal(valueErr)
    }

    if opened, openErr := cipher.Decrypt(string(stored.([]byte))); nil != openErr || "plain" != opened {
        t.Fatalf("expected the column written under the open application's key, got %q %v", opened, openErr)
    }
}

func causes(err error) string {
    texts := make([]string, 0)
    for current := err; nil != current; current = errors.Unwrap(current) {
        texts = append(texts, current.Error())
    }

    return strings.Join(texts, ": ")
}

func TestApplication_ASecondApplicationUnderAnotherKeyBootsOnlyOnceTheFirstClosed(t *testing.T) {
    for name, byFactory := range map[string]bool{"cipher": false, "cipher factory": true} {
        t.Run(name, func(t *testing.T) {
            productionProcess(t)

            refused := newEncryptingApplication(t, cipherUnder(3), byFactory)
            refused.RegisterModule(refusingModule{})
            if _, refusedErr := refused.HttpHandler(); false == strings.Contains(causes(refusedErr), "refused midway") {
                t.Fatalf("expected the boot refused midway, got %v", refusedErr)
            }

            first := newEncryptingApplication(t, cipherUnder(1), byFactory)
            if _, firstErr := first.HttpHandler(); nil != firstErr {
                t.Fatalf("expected a boot after one refused midway, got %s", causes(firstErr))
            }

            _, secondErr := newEncryptingApplication(t, cipherUnder(2), byFactory).HttpHandler()
            if false == strings.Contains(causes(secondErr), "two applications open in one process") {
                t.Fatalf("expected the second application refused, got %v", secondErr)
            }
            expectColumnUnder(t, cipherUnder(1))

            if closeErr := first.CloseWithContext(context.Background()); nil != closeErr {
                t.Fatal(closeErr)
            }

            if _, thirdErr := newEncryptingApplication(t, cipherUnder(2), byFactory).HttpHandler(); nil != thirdErr {
                t.Fatalf("expected a boot once the first closed, got %s", causes(thirdErr))
            }
            expectColumnUnder(t, cipherUnder(2))
        })
    }
}
