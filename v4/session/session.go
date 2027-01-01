package session

import (
    "crypto/rand"
    "encoding/hex"
    "sync"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/internal"
    sessioncontract "github.com/precision-soft/melody/v4/session/contract"
)

type Session struct {
    id       string
    mutex    sync.RWMutex
    values   map[string]any
    modified bool
    cleared  bool
    /* minted marks an id nothing is stored under yet: minted by the manager and never saved, so a rotation of it has no entry to remove and no copy to bury */
    minted bool
    /* placeReserved marks a minted id a rotation's delete reserved a place for, so a second rotation hands the place on and a clear frees it */
    placeReserved bool
    /* account is the manager's, persisted under SessionKeyAccount and never among the values */
    account       string
    admissionOwed bool
    /* admissionRecovered marks a session loaded with SessionKeyAdmissionPending: an admission it owes runs before the write, so an id ended meanwhile is never counted again */
    admissionRecovered bool
    /* ttl is the manager's, persisted under SessionKeyTtl and never among the values; absent is the manager's Ttl */
    ttl bound.Duration
    /* signedInAt is the manager's, persisted under SessionKeySignedInAt and never among the values */
    signedInAt    time.Time
    hasSignedInAt bool
    storedTtl     bound.Duration
    /* clampedUntil is the end a load under a lowered maximum gave the entry, so a touch never moves the expiry past it */
    clampedUntil    time.Time
    hasClampedUntil bool
    /* storedAsOf is the last instant the manager knew the entry stored, a load or a save of its own; zero before either */
    storedAsOf time.Time
}

/* Ttl answers the session's own lifetime, set through Manager.SetSessionTtl and carried by its saves, touches and rotations; absent when the session lives by the manager's Ttl. */
func (instance *Session) Ttl() bound.Duration {
    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    return instance.ttl
}

/* SignedInAt answers the instant AdmitSession recorded the session's account at, carried by its saves and rotations, and whether the session has one. */
func (instance *Session) SignedInAt() (time.Time, bool) {
    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    return instance.signedInAt, instance.hasSignedInAt
}

/* StoredTtl answers the ttl the session's last save or touch through the manager stored it under, its own or the manager's cut to what is left of the absolute lifetime; absent before the first save or touch. */
func (instance *Session) StoredTtl() bound.Duration {
    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    return instance.storedTtl
}

func (instance *Session) recordSignIn(signedInAt time.Time) {
    instance.mutex.Lock()
    instance.signedInAt = signedInAt
    instance.hasSignedInAt = true
    instance.mutex.Unlock()
}

func (instance *Session) clampEnd() (time.Time, bool) {
    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    return instance.clampedUntil, instance.hasClampedUntil
}

func (instance *Session) recordStoredTtl(ttl bound.Duration) {
    instance.mutex.Lock()
    instance.storedTtl = ttl
    instance.mutex.Unlock()
}

/* recordTtl marks the session modified, so the save that follows persists the ttl */
func (instance *Session) recordTtl(ttl bound.Duration) {
    instance.mutex.Lock()
    instance.ttl = ttl
    instance.modified = true
    instance.mutex.Unlock()
}

/* AdmissionOwed answers whether the session is one the manager loaded with an admission its request never completed, which a read that changes nothing settles through Manager.TouchSession; false for every other session, a decorator included. */
func AdmissionOwed(sessionInstance sessioncontract.Session) bool {
    concreteSession, isConcrete := sessionInstance.(*Session)
    if false == isConcrete {
        return false
    }

    return "" != concreteSession.accountOf() && true == concreteSession.recoversAdmission()
}

/* HoldsReservedPlace answers whether the session is one a rotation minted and reserved a capped storage's place for, never saved since, which a request ending without its save frees through Manager.DeleteSession; false for every other session, a decorator included. */
func HoldsReservedPlace(sessionInstance sessioncontract.Session) bool {
    concreteSession, isConcrete := sessionInstance.(*Session)
    if false == isConcrete {
        return false
    }

    return true == concreteSession.isMinted() && true == concreteSession.holdsReservedPlace()
}

/* StoresNothing answers whether the session is one the manager minted and never stored, holding no reserved place, so a clear of it has nothing to remove; false for every other session, a decorator included. */
func StoresNothing(sessionInstance sessioncontract.Session) bool {
    concreteSession, isConcrete := sessionInstance.(*Session)
    if false == isConcrete {
        return false
    }

    return true == concreteSession.isMinted() && false == concreteSession.holdsReservedPlace()
}

func (instance *Session) isMinted() bool {
    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    return instance.minted
}

func (instance *Session) holdsReservedPlace() bool {
    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    return instance.placeReserved
}

func (instance *Session) markStored(asOf time.Time) {
    instance.mutex.Lock()
    instance.storedAsOf = asOf
    instance.minted = false
    instance.placeReserved = false
    instance.mutex.Unlock()
}

func (instance *Session) lastKnownStored() time.Time {
    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    return instance.storedAsOf
}

/* a failed save keeps a reserved place held, so the request's end still frees it; any other id may be stored and is removed by a later rotation */
func (instance *Session) markSaveFailed() {
    instance.mutex.Lock()
    if false == instance.placeReserved {
        instance.minted = false
    }
    instance.mutex.Unlock()
}

func (instance *Session) accountOf() string {
    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    return instance.account
}

func (instance *Session) owesAdmission() bool {
    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    return instance.admissionOwed
}

func (instance *Session) recoversAdmission() bool {
    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    return true == instance.admissionOwed && true == instance.admissionRecovered
}

/* recordAccount marks the session modified, so the save that settles the admission persists the account */
func (instance *Session) recordAccount(account string) {
    instance.mutex.Lock()
    instance.account = account
    instance.admissionOwed = true
    instance.modified = true
    instance.mutex.Unlock()
}

func (instance *Session) settleAdmission() {
    instance.mutex.Lock()
    instance.admissionOwed = false
    instance.mutex.Unlock()
}

func (instance *Session) Id() string {
    return instance.id
}

/* Get hands out a copy at the depth All copies at: a live nested value mutated in place would change the session without Set marking it modified, so the change would never persist. Read, mutate the copy, Set it back. */
func (instance *Session) Get(key string) any {
    instance.mutex.RLock()
    value, exists := instance.values[key]
    instance.mutex.RUnlock()

    if false == exists {
        return nil
    }

    return internal.CopyAnyValue(value)
}

func (instance *Session) String(key string) string {
    value := instance.Get(key)
    if nil == value {
        return ""
    }

    stringValue, ok := value.(string)
    if false == ok {
        return ""
    }

    return stringValue
}

/* Set stores its own copy of value under key; see .documentation/package/SESSION.md. */
func (instance *Session) Set(key string, value any) {
    ownedValue := internal.CopyAnyValue(value)

    instance.mutex.Lock()
    instance.values[key] = ownedValue
    instance.modified = true
    instance.mutex.Unlock()
}

func (instance *Session) Has(key string) bool {
    instance.mutex.RLock()
    _, exists := instance.values[key]
    instance.mutex.RUnlock()

    return exists
}

func (instance *Session) Delete(key string) {
    instance.mutex.Lock()
    _, exists := instance.values[key]
    if true == exists {
        delete(instance.values, key)
        instance.modified = true
    }
    instance.mutex.Unlock()
}

/* Clear ends the session, and the ending latches; see .documentation/package/SESSION.md. */
func (instance *Session) Clear() {
    instance.mutex.Lock()
    instance.values = make(map[string]any)
    instance.modified = true
    instance.cleared = true
    instance.mutex.Unlock()
}

/* All hands out a copy at the depth Set describes, the depth both storages copy at, so mutating it cannot change the live session without Set. */
func (instance *Session) All() map[string]any {
    instance.mutex.RLock()
    result := internal.CopyAnyMap(instance.values)
    instance.mutex.RUnlock()

    return result
}

/* Snapshot reads the values, the modified flag and the cleared flag under one lock acquisition, so a concurrent Clear cannot land between them. */
func (instance *Session) Snapshot() (map[string]any, bool, bool) {
    instance.mutex.RLock()
    values := internal.CopyAnyMap(instance.values)
    modified := instance.modified
    cleared := instance.cleared
    instance.mutex.RUnlock()

    return values, modified, cleared
}

func (instance *Session) IsModified() bool {
    instance.mutex.RLock()
    value := instance.modified
    instance.mutex.RUnlock()

    return value
}

func (instance *Session) IsCleared() bool {
    instance.mutex.RLock()
    value := instance.cleared
    instance.mutex.RUnlock()

    return value
}

var _ sessioncontract.Session = (*Session)(nil)

func generateSessionId() string {
    bytes := make([]byte, 16)

    readCount, err := rand.Read(bytes)
    if nil != err {
        exception.Panic(
            exception.NewError("could not generate session id", nil, err),
        )
    }

    if 16 != readCount {
        exception.Panic(
            exception.NewError("generated invalid session id", nil, nil),
        )
    }

    return hex.EncodeToString(bytes)
}

func isValidSessionId(sessionId string) bool {
    if 32 != len(sessionId) {
        return false
    }

    for index := 0; index < len(sessionId); index++ {
        character := sessionId[index]

        isLowerHex := 'a' <= character && 'f' >= character
        isDigit := '0' <= character && '9' >= character

        if false == isLowerHex && false == isDigit {
            return false
        }
    }

    return true
}
