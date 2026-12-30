package encrypt

import (
    "bytes"
    "maps"
    "reflect"
    "slices"
    "strings"

    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
)

/* openRegistration is what one application outside development reads its encrypted columns under, for as long as its teardown has not ended */
type openRegistration struct {
    ciphers  map[string]Cipher
    bindings map[reflect.Type]sealBinding
    finished func() bool
    /* the application reads through its own bound dialects alone, so the process-wide tables must stay empty while it is open */
    dialectsOnly bool
}

/* guarded by cipherRegistryMutex */
var openRegistrations []*openRegistration

/* teardownProbe answers nil for a container that reports no closed state: its application could never be told closed */
func teardownProbe(serviceContainer containercontract.Container) func() bool {
    if true == exception.IsNil(serviceContainer) {
        return nil
    }

    if reporter, reports := serviceContainer.(interface{ TeardownFinished() bool }); true == reports {
        return reporter.TeardownFinished
    }

    if reporter, reports := serviceContainer.(interface{ IsClosed() bool }); true == reports {
        return reporter.IsClosed
    }

    return nil
}

func openRegistrationsLocked() []*openRegistration {
    open := make([]*openRegistration, 0, len(openRegistrations))
    for _, registration := range openRegistrations {
        if false == registration.finished() {
            open = append(open, registration)
        }
    }

    openRegistrations = open

    return open
}

/* replaceRegistriesBesideOpenApplications replaces the tables as replaceRegistries does, unless an application still open would read or write under another cipher or binding afterwards; a default cipher the boot has yet to build leaves the open application's in place until installBuiltCipher judges it */
func replaceRegistriesBesideOpenApplications(ciphers map[string]Cipher, bindings map[reflect.Type]sealBinding, defaultCipherPending bool) (uint64, *exception.Error) {
    cipherRegistryMutex.Lock()
    defer cipherRegistryMutex.Unlock()

    ciphers = maps.Clone(ciphers)
    for _, registration := range openRegistrationsLocked() {
        if true == registration.dialectsOnly {
            return 0, mixedApplicationsRefusal()
        }

        if openDefault, exists := registration.ciphers[defaultCipherName]; true == exists && true == defaultCipherPending {
            ciphers[defaultCipherName] = openDefault
        }

        if refusal := registration.refusalUnder(ciphers, bindings); nil != refusal {
            return 0, refusal
        }
    }

    return replaceRegistriesLocked(ciphers, bindings), nil
}

/* claimOpenRegistration refuses an application whose tables another one replaced between its RegisterServices and this claim */
func claimOpenRegistration(registration *openRegistration) *exception.Error {
    cipherRegistryMutex.Lock()
    defer cipherRegistryMutex.Unlock()

    open := openRegistrationsLocked()
    for _, other := range open {
        if other.dialectsOnly != registration.dialectsOnly {
            if true == other.dialectsOnly {
                /* the refused application may have filled the tables before the other claimed them empty */
                replaceRegistriesLocked(map[string]Cipher{}, map[reflect.Type]sealBinding{})
            }

            return mixedApplicationsRefusal()
        }
    }

    if true == registration.dialectsOnly {
        openRegistrations = append(open, registration)

        return nil
    }

    sealBindingRegistryMutex.RLock()
    refusal := registration.refusalUnder(cipherRegistry, sealBindingRegistry)
    sealBindingRegistryMutex.RUnlock()

    if nil != refusal {
        return refusal
    }

    openRegistrations = append(open, registration)

    return nil
}

/* withdrawRegistriesForDialectsOnly empties the tables an earlier application left, so a database opened without the bound dialect is refused rather than written under that application's key */
func withdrawRegistriesForDialectsOnly() *exception.Error {
    cipherRegistryMutex.Lock()
    defer cipherRegistryMutex.Unlock()

    for _, registration := range openRegistrationsLocked() {
        if false == registration.dialectsOnly {
            return mixedApplicationsRefusal()
        }
    }

    replaceRegistriesLocked(map[string]Cipher{}, map[reflect.Type]sealBinding{})

    return nil
}

func mixedApplicationsRefusal() *exception.Error {
    return exception.NewError(
        "two applications open in one process disagree on ModuleConfig.BoundDialectsOnly: the one without it fills the process-wide cipher table, and a database of the other opened without its bound dialect would write under that key; set it in every application of the process",
        map[string]any{"field": "ModuleConfig.BoundDialectsOnly"},
        nil,
    )
}

/* withdrawRegistries leaves only what the applications still open read */
func withdrawRegistries() {
    cipherRegistryMutex.Lock()
    defer cipherRegistryMutex.Unlock()

    ciphers := map[string]Cipher{}
    bindings := map[reflect.Type]sealBinding{}
    for _, registration := range openRegistrationsLocked() {
        if true == registration.dialectsOnly {
            continue
        }

        maps.Copy(ciphers, registration.ciphers)
        maps.Copy(bindings, registration.bindings)
    }

    replaceRegistriesLocked(ciphers, bindings)
}

func (instance *openRegistration) refusalUnder(ciphers map[string]Cipher, bindings map[reflect.Type]sealBinding) *exception.Error {
    for _, name := range slices.Sorted(maps.Keys(instance.ciphers)) {
        if replacement, exists := ciphers[name]; false == exists || false == sameCipher(instance.ciphers[name], replacement) {
            return openApplicationRefusal(map[string]any{"cipherName": name})
        }
    }

    markers := slices.SortedFunc(maps.Keys(instance.bindings), func(left reflect.Type, right reflect.Type) int {
        return strings.Compare(left.String(), right.String())
    })

    for _, marker := range markers {
        binding := instance.bindings[marker]
        if replacement, exists := bindings[marker]; false == exists || binding != replacement {
            return openApplicationRefusal(map[string]any{"marker": marker.String(), "sealBinding": binding.label})
        }
    }

    return nil
}

func openApplicationRefusal(context map[string]any) *exception.Error {
    return exception.NewError(
        "two applications open in one process configure the encrypt module differently: the columns read one process-wide table, so one of them would write under the other's key; close the first with CloseWithContext before booting the second, or run each in its own process",
        context,
        nil,
    )
}

/* sameCipher holds for one instance, and for two package ciphers over static key rings that hold the same keys and the same current one; any other provider may answer another key later */
func sameCipher(first Cipher, second Cipher) bool {
    firstValue, secondValue := reflect.ValueOf(first), reflect.ValueOf(second)
    if true == firstValue.IsValid() && true == secondValue.IsValid() && firstValue.Type() == secondValue.Type() && true == firstValue.Comparable() && true == secondValue.Comparable() && first == second {
        return true
    }

    firstPackage, firstIsPackage := first.(*aes256Cipher)
    secondPackage, secondIsPackage := second.(*aes256Cipher)
    if false == firstIsPackage || false == secondIsPackage {
        return false
    }

    firstKeys, firstIsStatic := firstPackage.keys.(*StaticKeyProvider)
    secondKeys, secondIsStatic := secondPackage.keys.(*StaticKeyProvider)
    if false == firstIsStatic || false == secondIsStatic || nil == firstKeys || nil == secondKeys {
        return false
    }

    return firstKeys.currentKeyId == secondKeys.currentKeyId && maps.EqualFunc(firstKeys.keysById, secondKeys.keysById, bytes.Equal)
}
