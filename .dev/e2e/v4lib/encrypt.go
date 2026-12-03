package main

import (
    "database/sql/driver"
    "encoding/json"
    "fmt"
    "strings"

    "github.com/precision-soft/melody/integrations/bunorm/v4/encrypt"
    "github.com/precision-soft/melody/v4/container"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
)

/* the markers bind a column type to a key compartment, each naming a cipher the module installs under that name */
type crmCipherRef struct{}

func (instance crmCipherRef) CipherName() string {
    return "crm"
}

type billingCipherRef struct{}

func (instance billingCipherRef) CipherName() string {
    return "billing"
}

type unregisteredCipherRef struct{}

func (instance unregisteredCipherRef) CipherName() string {
    return "unregistered"
}

/* two columns of one compartment, each sealed bound to its own label */
type ibanSealRef struct{}

func (instance ibanSealRef) CipherName() string {
    return "crm"
}

func (instance ibanSealRef) SealBinding() string {
    return "customer.iban"
}

type noteSealRef struct{}

func (instance noteSealRef) CipherName() string {
    return "crm"
}

func (instance noteSealRef) SealBinding() string {
    return "customer.note"
}

/* harnessRegistrar hands the module a container to register into, the way an application does at boot */
type harnessRegistrar struct {
    containercontract.Container
}

func (instance harnessRegistrar) RegisterService(serviceName string, provider any, options containercontract.RegisterOptions) {
    instance.MustRegister(serviceName, provider, options)
}

/* runEncryptCompartmentCheck installs two compartments through the v4 encrypt module, each with a key provider of its own: a column round trips through its compartment and the other cannot read it, the deterministic variant is searchable inside one and differs across them, every rendering is redacted, an unregistered compartment refuses rather than fall back, and a seal bound to one column does not open through another of the same compartment */
func runEncryptCompartmentCheck() {
    crmCipher := encrypt.NewCipher(encrypt.NewStaticKeyProvider(encrypt.KeyRing{CurrentKeyId: "crm-v1", Keys: map[string][]byte{"crm-v1": []byte("0123456789abcdef0123456789abcdef")}}))
    billingCipher := encrypt.NewCipher(encrypt.NewStaticKeyProvider(encrypt.KeyRing{CurrentKeyId: "billing-v1", Keys: map[string][]byte{"billing-v1": []byte("fedcba9876543210fedcba9876543210")}}))

    encrypt.NewModule(encrypt.ModuleConfig{
        Contexts: []encrypt.CommandContextConfig{
            {Name: "crm", Cipher: crmCipher},
            {Name: "billing", Cipher: billingCipher},
        },
        SealBindings: []encrypt.SealBindingConfig{{Reference: ibanSealRef{}}, {Reference: noteSealRef{}}},
    }).RegisterServices(harnessRegistrar{Container: container.NewContainer(container.ContainerConfig{})})

    plaintext := "RO49 AAAA 1B31 0075 9384 0000"
    crmColumn := encrypt.EncryptedStringFor[crmCipherRef](plaintext)
    ciphertext := driverValueString(crmColumn.Value())
    if true == strings.Contains(ciphertext, plaintext) {
        fail("v4 encrypt: the ciphertext contains the plaintext")
    }

    var restored encrypt.EncryptedStringFor[crmCipherRef]
    if scanErr := restored.Scan(ciphertext); nil != scanErr || plaintext != string(restored) {
        fail("v4 encrypt: the crm column read back %q (%v), wanted the plaintext", string(restored), scanErr)
    }
    pass("v4 encrypt: a compartment's column round trips through its own cipher")

    var crossColumn encrypt.EncryptedStringFor[billingCipherRef]
    if crossErr := crossColumn.Scan(ciphertext); nil == crossErr || plaintext == string(crossColumn) {
        fail("v4 encrypt: the billing compartment read a crm ciphertext (err %v)", crossErr)
    }
    if ciphertext == driverValueString(encrypt.EncryptedStringFor[billingCipherRef](plaintext).Value()) {
        fail("v4 encrypt: both compartments sealed the same plaintext alike")
    }
    pass("v4 encrypt: the compartments are isolated, billing cannot read crm, and their ciphertexts differ")

    firstDeterministic := encrypt.EncryptedDeterministicStringFor[crmCipherRef](plaintext)
    firstStored := driverValueString(firstDeterministic.Value())
    if firstStored != driverValueString(encrypt.EncryptedDeterministicStringFor[crmCipherRef](plaintext).Value()) {
        fail("v4 encrypt: the deterministic cipher sealed one plaintext two ways")
    }
    if firstStored == driverValueString(encrypt.EncryptedDeterministicStringFor[billingCipherRef](plaintext).Value()) {
        fail("v4 encrypt: the deterministic seal is equal across compartments, so equality leaks across keys")
    }
    pass("v4 encrypt: deterministic values are searchable inside a compartment and differ across compartments")

    if true == strings.Contains(fmt.Sprintf("%v %s %+v %#v %v %#v", crmColumn, crmColumn, crmColumn, crmColumn, firstDeterministic, firstDeterministic), plaintext) {
        fail("v4 encrypt: the plaintext leaked through a formatting verb")
    }
    encoded, marshalErr := json.Marshal(map[string]any{"iban": crmColumn})
    if nil != marshalErr || true == strings.Contains(string(encoded), plaintext) || true == strings.Contains(crmColumn.LogValue().String(), plaintext) {
        fail("v4 encrypt: the plaintext leaked through json %s (%v) or the log value", encoded, marshalErr)
    }
    pass("v4 encrypt redacts the plaintext in string, format, log and json renderings")

    if _, unregisteredErr := encrypt.EncryptedStringFor[unregisteredCipherRef](plaintext).Value(); nil == unregisteredErr {
        fail("v4 encrypt: an unregistered compartment sealed with a fallback cipher")
    }
    pass("v4 encrypt refuses to seal for an unregistered compartment")

    ibanSeal := driverValueString(encrypt.EncryptedStringFor[ibanSealRef](plaintext).Value())

    var ibanRead encrypt.EncryptedStringFor[ibanSealRef]
    if scanErr := ibanRead.Scan(ibanSeal); nil != scanErr || plaintext != string(ibanRead) {
        fail("v4 encrypt: the bound iban column read back %q (%v)", string(ibanRead), scanErr)
    }

    var noteRead encrypt.EncryptedStringFor[noteSealRef]
    if moveErr := noteRead.Scan(ibanSeal); nil == moveErr || plaintext == string(noteRead) {
        fail("v4 encrypt: a seal bound to customer.iban opened through customer.note (err %v)", moveErr)
    }
    pass("v4 encrypt: a seal bound to customer.iban opens through its own column and not through customer.note, under one key")
}

/* driverValueString renders what a column hands the driver, a string or bytes */
func driverValueString(value driver.Value, valueErr error) string {
    if nil != valueErr {
        fail("v4 encrypt: column Value: %v", valueErr)
    }

    switch typed := value.(type) {
    case string:
        return typed
    case []byte:
        return string(typed)
    }

    fail("v4 encrypt: column Value returned %T, wanted a string or bytes", value)

    return ""
}
