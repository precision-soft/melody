package encrypt

import (
    "reflect"
    "regexp"
    "sync"

    "github.com/precision-soft/melody/v4/exception"
)

/* CipherReference binds a column type to a named cipher through the type system: a zero-size marker type implementing CipherName parameterizes EncryptedStringFor and EncryptedDeterministicStringFor, since database/sql gives Value and Scan no context. */
type CipherReference interface {
    CipherName() string
}

/* SealBindingReference is a CipherReference whose columns are sealed bound to a <table>.<column> label; see the README. */
type SealBindingReference interface {
    CipherReference

    SealBinding() string
}

/* DefaultCipherReference, embedded by value in a marker type, selects the cipher installed as ModuleConfig.Cipher, so a bound column can use the default cipher; any other marker naming the empty compartment is refused. */
type DefaultCipherReference struct{}

func (instance DefaultCipherReference) CipherName() string {
    return defaultCipherName
}

func (instance DefaultCipherReference) defaultCipherReference() {}

/* defaultCipherSelector is promoted by embedding DefaultCipherReference, and is the one way a marker may name the empty compartment */
type defaultCipherSelector interface {
    defaultCipherReference()
}

var sealBindingReferenceType = reflect.TypeOf((*SealBindingReference)(nil)).Elem()

var defaultCipherReferencePointerType = reflect.TypeOf((*DefaultCipherReference)(nil))

/* markerShapeDefect answers why a marker type cannot carry a binding, empty when it can: a marker holds no state, since the column reads the zero value of its type; a SealBinding on the pointer receiver would leave the value type unbound without a word; and DefaultCipherReference embedded by pointer promotes its methods over a nil pointer */
func markerShapeDefect(marker reflect.Type) string {
    if _, isBound := reflect.Zero(marker).Interface().(SealBindingReference); false == isBound && true == reflect.PointerTo(marker).Implements(sealBindingReferenceType) {
        return "cipher reference declares SealBinding on its pointer receiver; a marker's methods must have value receivers"
    }

    if reflect.Struct == marker.Kind() {
        for index := 0; index < marker.NumField(); index++ {
            if field := marker.Field(index); true == field.Anonymous && defaultCipherReferencePointerType == field.Type {
                return "cipher reference embeds DefaultCipherReference by pointer; embed it by value"
            }
        }
    }

    if _, isBound := reflect.Zero(marker).Interface().(SealBindingReference); true == isBound && 0 != marker.Size() {
        return "cipher reference of a seal binding holds fields; a marker must be a zero-size value type, since its column reads the zero value"
    }

    return ""
}

/* defaultCipherName is the entry ModuleConfig.Cipher is installed under; a context's name is never empty */
const defaultCipherName = ""

/* sealBindingLabelPattern is the label grammar, one canonical spelling per column, so two spellings of one column cannot silently be two bindings */
var sealBindingLabelPattern = regexp.MustCompile(`^[A-Za-z0-9_]{1,64}\.[A-Za-z0-9_]{1,64}$`)

var sealBindingRegistryMutex sync.RWMutex
var sealBindingRegistry = map[reflect.Type]sealBinding{}

func sealBindingOf(marker reflect.Type) (sealBinding, bool) {
    sealBindingRegistryMutex.RLock()
    defer sealBindingRegistryMutex.RUnlock()

    binding, declared := sealBindingRegistry[marker]

    return binding, declared
}

/* a process-wide table, since database/sql hands Value and Scan no context */
var cipherRegistryMutex sync.RWMutex
var cipherRegistry = map[string]Cipher{}

/* replaceRegistries installs one registration's whole state: the cipher table and the binding table are replaced, never merged, so a later application in the process keeps no cipher name and no marker of an earlier one; validateConfig has refused a nil cipher before */
func replaceRegistries(ciphers map[string]Cipher, bindings map[reflect.Type]sealBinding) uint64 {
    cipherRegistryMutex.Lock()
    defer cipherRegistryMutex.Unlock()

    return replaceRegistriesLocked(ciphers, bindings)
}

func replaceRegistriesLocked(ciphers map[string]Cipher, bindings map[reflect.Type]sealBinding) uint64 {
    sealBindingRegistryMutex.Lock()
    defer sealBindingRegistryMutex.Unlock()

    cipherRegistry = ciphers
    sealBindingRegistry = bindings
    registryGeneration++

    return registryGeneration
}

/* a cipher built at boot lands only in the tables of the registration that asked for it, read under the same lock that replaced them */
var registryGeneration uint64

/* installBuiltCipher adds one cipher to the table of the given generation through a copy, so a reader holding the current table is undisturbed; a table another registration installed since answers false and gets nothing, and so does a cipher other than the one an open application reads under that name, which the refusal names */
func installBuiltCipher(generation uint64, name string, cipherInstance Cipher, own *openRegistration) (bool, *exception.Error) {
    cipherRegistryMutex.Lock()
    defer cipherRegistryMutex.Unlock()

    if generation != registryGeneration {
        return false, nil
    }

    for _, registration := range openRegistrationsLocked() {
        if own == registration {
            continue
        }

        if installed, exists := registration.ciphers[name]; true == exists && false == sameCipher(installed, cipherInstance) {
            return false, openApplicationRefusal(map[string]any{"cipherName": name})
        }
    }

    if nil != own {
        own.ciphers[name] = cipherInstance
    }

    ciphers := make(map[string]Cipher, len(cipherRegistry)+1)
    for existingName, existingCipher := range cipherRegistry {
        ciphers[existingName] = existingCipher
    }

    ciphers[name] = cipherInstance
    cipherRegistry = ciphers

    return true, nil
}

func swapRegistries(ciphers map[string]Cipher, bindings map[reflect.Type]sealBinding) func() {
    cipherRegistryMutex.Lock()
    defer cipherRegistryMutex.Unlock()

    sealBindingRegistryMutex.Lock()
    defer sealBindingRegistryMutex.Unlock()

    previousCiphers, previousBindings := cipherRegistry, sealBindingRegistry
    cipherRegistry = ciphers
    sealBindingRegistry = bindings
    registryGeneration++

    return func() {
        replaceRegistries(previousCiphers, previousBindings)
    }
}

func cipherByName(name string) (Cipher, error) {
    cipherRegistryMutex.RLock()
    defer cipherRegistryMutex.RUnlock()

    cipherInstance, exists := cipherRegistry[name]
    if false == exists || nil == cipherInstance {
        if defaultCipherName == name {
            return nil, errCipherNotConfigured()
        }

        return nil, errNamedCipherNotConfigured(name)
    }

    return cipherInstance, nil
}

func errNamedCipherNotConfigured(name string) error {
    return exception.NewError(
        "no cipher is installed under this name; register the encrypt module with a context of this name and its Cipher",
        map[string]any{
            "cipherName": name,
        },
        nil,
    )
}
