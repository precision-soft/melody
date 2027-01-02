package encrypttest

import (
    "fmt"
    "strings"
    "testing"

    "github.com/precision-soft/melody/integrations/bunorm/v4/encrypt"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/uptrace/bun"
)

func TestNewFakeCipher_AnswersAnIdentityCipherKeptApartFromAnother(t *testing.T) {
    cipher := NewFakeCipher()

    sealed, encryptErr := cipher.Encrypt("plain", encrypt.EncryptOptions{})
    if nil != encryptErr || "plain" != sealed {
        t.Fatalf("expected the identity seal, got %q, %v", sealed, encryptErr)
    }

    opened, decryptErr := cipher.Decrypt(sealed)
    if nil != decryptErr || "plain" != opened {
        t.Fatalf("expected the identity open, got %q, %v", opened, decryptErr)
    }

    if cipher == NewFakeCipher() {
        t.Fatal("expected two fakes to compare apart")
    }
}

func TestInstall_AColumnSealsUnderTheInstalledCipherAndTheTableIsRestoredWhenTheTestEnds(t *testing.T) {
    t.Run("installed", func(t *testing.T) {
        Install(t, encrypt.ModuleConfig{Cipher: NewFakeCipher()})

        value, valueErr := encrypt.EncryptedString("plain").Value()
        if sealed, isBytes := value.([]byte); nil != valueErr || false == isBytes || "plain" != string(sealed) {
            t.Fatalf("expected the column sealed under the installed fake, got %v, %v", value, valueErr)
        }
    })

    if _, valueErr := encrypt.EncryptedString("plain").Value(); nil == valueErr {
        t.Fatal("expected the table the test replaced restored, with no cipher installed")
    }
}

func TestInstall_RefusesAConfigTheModuleRefuses(t *testing.T) {
    defer func() {
        if nil == recover() {
            t.Fatal("expected a database without a cipher refused as the module refuses it")
        }
    }()

    Install(t, encrypt.ModuleConfig{DatabaseFactory: func(runtimeInstance containercontract.Runtime) (*bun.DB, error) { return nil, nil }})
}

func TestInstall_RefusesACipherFactoryWhichOnlyABootCalls(t *testing.T) {
    defer func() {
        recovered := recover()
        if nil == recovered || false == strings.Contains(fmt.Sprint(recovered), "CipherFactory") {
            t.Fatalf("expected a cipher factory refused naming it, got %v", recovered)
        }
    }()

    Install(t, encrypt.ModuleConfig{CipherFactory: func(runtimeInstance containercontract.Runtime) (encrypt.Cipher, error) { return NewFakeCipher(), nil }})
}

func TestInstall_RefusesBoundDialectsOnlyWhoseColumnsReadNoProcessTable(t *testing.T) {
    defer func() {
        recovered := recover()
        if nil == recovered || false == strings.Contains(fmt.Sprint(recovered), "BoundDialectsOnly") {
            t.Fatalf("expected the option refused naming it, got %v", recovered)
        }
    }()

    Install(t, encrypt.ModuleConfig{Cipher: NewFakeCipher(), BoundDialectsOnly: true})
}

func TestInstallForPackage_AColumnSealsUnderTheInstalledCipherUntilTheRestoreIsCalled(t *testing.T) {
    restore := InstallForPackage(encrypt.ModuleConfig{Cipher: NewFakeCipher()})

    value, valueErr := encrypt.EncryptedString("plain").Value()
    restore()

    if sealed, isBytes := value.([]byte); nil != valueErr || false == isBytes || "plain" != string(sealed) {
        t.Fatalf("expected the column sealed under the installed fake, got %v, %v", value, valueErr)
    }

    if _, restoredErr := encrypt.EncryptedString("plain").Value(); nil == restoredErr {
        t.Fatal("expected the replaced table restored, with no cipher installed")
    }
}

func TestInstallForPackage_ATestInstallsItsOwnCipherOverThePackagesAndGivesItBack(t *testing.T) {
    restore := InstallForPackage(encrypt.ModuleConfig{Cipher: NewFakeCipher()})
    defer restore()

    t.Run("its own", func(t *testing.T) {
        Install(t, encrypt.ModuleConfig{Cipher: NewFakeCipher()})
    })

    if _, valueErr := encrypt.EncryptedString("plain").Value(); nil != valueErr {
        t.Fatalf("expected the package's cipher back once the test ended, got %v", valueErr)
    }
}

func TestInstallForPackage_RefusesACipherFactoryWhichOnlyABootCalls(t *testing.T) {
    defer func() {
        recovered := recover()
        if nil == recovered || false == strings.Contains(fmt.Sprint(recovered), "CipherFactory") {
            t.Fatalf("expected a cipher factory refused naming it, got %v", recovered)
        }
    }()

    InstallForPackage(encrypt.ModuleConfig{CipherFactory: func(runtimeInstance containercontract.Runtime) (encrypt.Cipher, error) { return NewFakeCipher(), nil }})
}
