package encrypt

import (
    "fmt"
    "reflect"
    "strings"
    "testing"
)

func TestCipherByName_UnconfiguredNamesError(t *testing.T) {
    if _, cipherErr := cipherByName("missing"); nil == cipherErr || false == strings.Contains(cipherErr.Error(), "no cipher is installed under this name; register the encrypt module with a context of this name and its Cipher") {
        t.Fatalf("expected the named refusal to name the module context, got %v", cipherErr)
    }

    if _, cipherErr := cipherByName(defaultCipherName); nil == cipherErr {
        t.Fatalf("expected an error for the unconfigured default cipher")
    }
}

func TestCipherRegistry_NamedAndDefaultEntriesAreIndependent(t *testing.T) {
    defaultCipher := newFakeCipher()
    namedCipher := newFakeCipher()

    installCipher(t, defaultCipherName, defaultCipher)
    installCipher(t, "crm", namedCipher)

    if defaultCipher == namedCipher {
        t.Fatalf("the two fakes are the same value, so neither assertion below can fail")
    }

    resolvedDefault, defaultErr := cipherByName(defaultCipherName)
    if nil != defaultErr || defaultCipher != resolvedDefault {
        t.Fatalf("expected the default entry: %v %v", resolvedDefault, defaultErr)
    }

    resolvedNamed, namedErr := cipherByName("crm")
    if nil != namedErr || namedCipher != resolvedNamed {
        t.Fatalf("expected the named entry: %v %v", resolvedNamed, namedErr)
    }
}

func TestStoreCipher_RefusesATypedNilCipher(t *testing.T) {
    defer func() {
        recovered := recover()
        if nil == recovered {
            t.Fatalf("expected the typed-nil cipher to be refused")
        }

        if false == strings.Contains(fmt.Sprintf("%v", recovered), "cipher instance is nil") {
            t.Fatalf("expected the panic to name the nil cipher, got %v", recovered)
        }
    }()

    var cipherInstance *fakeCipher

    storeCipher(defaultCipherName, cipherInstance)
}

func TestStoreCipher_RefusesABareNilCipher(t *testing.T) {
    assertPanics(t, func() {
        storeCipher(defaultCipherName, nil)
    })
}

func TestStoreCipher_ASecondInstallReplacesTheFirst(t *testing.T) {
    first := newFakeCipher()
    second := newFakeCipher()

    installCipher(t, defaultCipherName, first)
    storeCipher(defaultCipherName, second)

    resolved, resolveErr := cipherByName(defaultCipherName)
    if nil != resolveErr || second != resolved {
        t.Fatalf("expected the second cipher: %v %v", resolved, resolveErr)
    }
}

func TestReplaceRegistries_AnswersTheGenerationItInstalled(t *testing.T) {
    preserveRegistries(t)

    first := replaceRegistries(map[string]Cipher{}, map[reflect.Type]sealBinding{})
    second := replaceRegistries(map[string]Cipher{}, map[reflect.Type]sealBinding{})

    installedUnderCurrent, currentRefusal := installBuiltCipher(second, defaultCipherName, newFakeCipher(), nil)
    installedUnderReplaced, replacedRefusal := installBuiltCipher(first, defaultCipherName, newFakeCipher(), nil)
    if first+1 != second || false == installedUnderCurrent || true == installedUnderReplaced || nil != currentRefusal || nil != replacedRefusal {
        t.Fatalf("expected each replacement to answer its own generation, got %d then %d", first, second)
    }
}
