package encrypt

import (
    "strings"
    "testing"

    "github.com/precision-soft/melody/v4/exception"
)

func newUnwrapperTestCipher() Cipher {
    return NewCipher(NewStaticKeyProvider(KeyRing{CurrentKeyId: "v1", Keys: map[string][]byte{"v1": newKey(7)}}), CipherConfig{})
}

func TestSealerOf_ADecoratorThatDoesNotUnwrapIsStillRefused(t *testing.T) {
    if _, isSealer := sealerOf(wrappedCipher{Cipher: newUnwrapperTestCipher()}); true == isSealer {
        t.Fatalf("expected a decorator without Unwrap to answer no sealer")
    }

    if _, isSealer := sealerOf(newFakeCipher()); true == isSealer {
        t.Fatalf("expected the fake cipher to answer no sealer")
    }
}

func TestSealerOf_FollowsUnwrapToThePackageCipherThroughEightLinks(t *testing.T) {
    packageCipher := newUnwrapperTestCipher()

    sealer, isSealer := sealerOf(newUnwrappingChain(packageCipher, maxCipherUnwrapDepth))
    if false == isSealer || packageCipher != sealer.(Cipher) {
        t.Fatalf("expected the package cipher at the end of an eight-link chain, got %v %v", sealer, isSealer)
    }
}

func TestSealerOf_StopsAtANilOrTypedNilAnswer(t *testing.T) {
    var typedNil *unwrappingCipher

    for name, answer := range map[string]Cipher{"nil": nil, "typed nil": typedNil} {
        if _, isSealer := sealerOf(&unwrappingCipher{inner: answer}); true == isSealer {
            t.Fatalf("%s: expected no sealer behind a nil answer", name)
        }

        if _, chainErr := unwrapCipherChain(&unwrappingCipher{inner: answer}); nil != chainErr {
            t.Fatalf("%s: expected a nil answer to end the chain without an error, got: %v", name, chainErr)
        }
    }
}

func TestSealerOf_RefusesAChainThatCyclesAndOnePastEightLinks(t *testing.T) {
    cycling := &unwrappingCipher{}
    cycling.inner = &unwrappingCipher{inner: cycling}

    tooDeep := newUnwrappingChain(newUnwrapperTestCipher(), maxCipherUnwrapDepth+1)

    for name, testCase := range map[string]struct {
        cipher  Cipher
        message string
    }{
        "cycle":    {cipher: cycling, message: "already in the chain"},
        "too deep": {cipher: tooDeep, message: "past the maximum depth"},
    } {
        if _, isSealer := sealerOf(testCase.cipher); true == isSealer {
            t.Fatalf("%s: expected no sealer", name)
        }

        if _, chainErr := unwrapCipherChain(testCase.cipher); nil == chainErr || false == strings.Contains(chainErr.Error(), testCase.message) {
            t.Fatalf("%s: expected the chain refused, got: %v", name, chainErr)
        }

        refusal := recoverRefusalContext(t, func() {
            NewModule(ModuleConfig{Cipher: testCase.cipher}).RegisterServices(newModuleRegistrar())
        })
        if "ModuleConfig.Cipher" != refusal["field"] {
            t.Fatalf("%s: expected the module refusal to name ModuleConfig.Cipher, got %v", name, refusal)
        }

        contextRefusal := recoverRefusalContext(t, func() {
            NewModule(ModuleConfig{Contexts: []CommandContextConfig{{Name: "crm", Cipher: testCase.cipher}}}).RegisterServices(newModuleRegistrar())
        })
        if "CommandContextConfig.Cipher" != contextRefusal["field"] || "crm" != contextRefusal["context"] {
            t.Fatalf("%s: expected the module refusal to name the context's cipher, got %v", name, contextRefusal)
        }

        migratorRefusal := recoverRefusalContext(t, func() {
            NewMigrator(newMysqlDatabase(), testCase.cipher)
        })
        if "cipher" != migratorRefusal["argument"] {
            t.Fatalf("%s: expected the migrator refusal to name its cipher, got %v", name, migratorRefusal)
        }
    }
}

func TestUnwrapCipherChain_ARefusalNamesTheDepthAndTheCipherTypesOfTheChain(t *testing.T) {
    tooDeepErr := chainRefusalOf(t, newUnwrappingChain(newUnwrapperTestCipher(), maxCipherUnwrapDepth+1))
    tooDeepContext := exception.FromError(tooDeepErr).Context()
    if maxCipherUnwrapDepth != tooDeepContext["maximum"] || maxCipherUnwrapDepth+1 != tooDeepContext["depth"] {
        t.Fatalf("expected the maximum and the depth reached, got %v", tooDeepContext)
    }

    if chain, _ := tooDeepContext["chain"].([]string); maxCipherUnwrapDepth+1 != len(chain) || "*encrypt.unwrappingCipher" != chain[0] {
        t.Fatalf("expected the cipher types of the chain, got %v", tooDeepContext["chain"])
    }

    cycling := &unwrappingCipher{}
    cycling.inner = &transformingCipher{inner: cycling}

    cycleContext := exception.FromError(chainRefusalOf(t, cycling)).Context()
    if chain, _ := cycleContext["chain"].([]string); 2 != len(chain) || "*encrypt.unwrappingCipher" != chain[0] || "*encrypt.transformingCipher" != chain[1] {
        t.Fatalf("expected the cipher types of the chain, got %v", cycleContext)
    }

    if "*encrypt.unwrappingCipher" != cycleContext["closingCipher"] || 2 != cycleContext["depth"] {
        t.Fatalf("expected the cipher closing the cycle and the depth reached, got %v", cycleContext)
    }

    migratorRefusal := recoverRefusalContext(t, func() {
        NewMigrator(newMysqlDatabase(), newUnwrappingChain(newUnwrapperTestCipher(), maxCipherUnwrapDepth+1))
    })
    if "cipher" != migratorRefusal["argument"] || maxCipherUnwrapDepth != migratorRefusal["maximum"] || nil == migratorRefusal["chain"] {
        t.Fatalf("expected the refusal to keep the walk's context beside the argument, got %v", migratorRefusal)
    }
}

func chainRefusalOf(t *testing.T, cipherInstance Cipher) error {
    t.Helper()

    _, chainErr := unwrapCipherChain(cipherInstance)
    if nil == chainErr {
        t.Fatalf("expected the chain refused")
    }

    return chainErr
}

func sealerOf(cipherInstance Cipher) (valueSealer, bool) {
    sealer, chainErr := unwrapCipherChain(cipherInstance)

    return sealer, nil == chainErr && nil != sealer
}
