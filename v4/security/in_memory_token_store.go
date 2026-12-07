package security

import (
    "crypto/rand"
    "errors"
    "sync"
    "time"
    "unicode/utf8"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/clock"
    clockcontract "github.com/precision-soft/melody/v4/clock/contract"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/internal"
    securitycontract "github.com/precision-soft/melody/v4/security/contract"
)

/* InMemoryTokenStoreConfig is what the in-memory store declares at construction; the zero value is the default. */
type InMemoryTokenStoreConfig struct {
    /* MaxEntries bounds the tokens stored at once: at the ceiling, after the lapsed and the revoked ones are swept, Put refuses a token it does not already hold with ErrTokenStoreFull, marked as an infrastructure failure, so a flood never evicts a live token. 100,000 by default, at least 1, unlimited for a store bounded by its tokens' lifetimes alone. RevokeAll is never refused at the ceiling: the generations are bounded by the users and devices that revoked, and a refused revocation would be a bypass. */
    MaxEntries bound.Count

    /* SweepInterval is how often a write (Put, Delete, DeleteByUser, RevokeAll) first drops the lapsed and the revoked stored tokens, so a store nothing purges by hand does not grow without end: 1m by default, at least 1s, since each sweep walks every stored token under the store's lock, unlimited leaving it to PurgeExpired. Neither the sweep nor PurgeExpired drops a revocation generation: a counter dropped would start again from zero and hand back the tokens issued under the generations it had passed, a stateless token included, so the counters live as long as the store, one per user and device that revoked. */
    SweepInterval bound.Duration

    /* Clock is where the issue stamps and the expiries are read; nil is the system clock. Revocation reads no clock. */
    Clock clockcontract.Clock

    /* MaxIdentifierBytes bounds the user and the device identifier Put and RevokeAll accept, each a key the store keeps, a generation held as long as the store: past it the call is refused naming the identifier's field and its length, never its bytes. 255 by default, at least 1, unlimited for identifiers the application bounds itself. */
    MaxIdentifierBytes bound.Count

    /* MaxDeviceGenerations bounds the device revocation counters one user keeps: a RevokeAll naming a device past it folds the user's oldest device counter, the one raised longest ago, into the user's counter, raising it, so every token of that user is revoked and none a dropped counter would hand back resolves again. 1,024 by default, at least 1, unlimited for device identifiers the application bounds itself. */
    MaxDeviceGenerations bound.Count
}

/* ErrTokenStoreFull is in the chain of a Put the in-memory store refused at InMemoryTokenStoreConfig.MaxEntries. */
var ErrTokenStoreFull = errors.New("the token store is full")

var inMemoryTokenStoreMaxEntriesRule = bound.Rule[int]{
    Name:              "InMemoryTokenStoreConfig.MaxEntries",
    Default:           100_000,
    Minimum:           1,
    UnlimitedAdmitted: true,
}

var inMemoryTokenStoreMaxIdentifierBytesRule = bound.Rule[int]{
    Name:              "InMemoryTokenStoreConfig.MaxIdentifierBytes",
    Default:           255,
    Minimum:           1,
    UnlimitedAdmitted: true,
}

var inMemoryTokenStoreMaxDeviceGenerationsRule = bound.Rule[int]{
    Name:              "InMemoryTokenStoreConfig.MaxDeviceGenerations",
    Default:           1024,
    Minimum:           1,
    UnlimitedAdmitted: true,
}

var inMemoryTokenStoreSweepIntervalRule = bound.Rule[time.Duration]{
    Name:              "InMemoryTokenStoreConfig.SweepInterval",
    Default:           time.Minute,
    Minimum:           bound.TtlMinimum,
    UnlimitedAdmitted: true,
}

/* NewInMemoryTokenStore resolves the configuration, panicking on a field below its minimum by name, and builds the store under an incarnation of its own, drawn at random: a JWT stamped by another store, a previous process's included, is refused by a validator reading this one. */
func NewInMemoryTokenStore(config InMemoryTokenStoreConfig) *InMemoryTokenStore {
    maxEntries, maxEntriesErr := bound.Resolve(config.MaxEntries, inMemoryTokenStoreMaxEntriesRule)
    if nil != maxEntriesErr {
        exception.Panic(exception.FromError(maxEntriesErr))
    }

    sweepInterval, sweepIntervalErr := bound.Resolve(config.SweepInterval, inMemoryTokenStoreSweepIntervalRule)
    if nil != sweepIntervalErr {
        exception.Panic(exception.FromError(sweepIntervalErr))
    }

    maxIdentifierBytes, maxIdentifierBytesErr := bound.Resolve(config.MaxIdentifierBytes, inMemoryTokenStoreMaxIdentifierBytesRule)
    if nil != maxIdentifierBytesErr {
        exception.Panic(exception.FromError(maxIdentifierBytesErr))
    }

    maxDeviceGenerations, maxDeviceGenerationsErr := bound.Resolve(config.MaxDeviceGenerations, inMemoryTokenStoreMaxDeviceGenerationsRule)
    if nil != maxDeviceGenerationsErr {
        exception.Panic(exception.FromError(maxDeviceGenerationsErr))
    }

    clockInstance, clockErr := clock.ResolveOptionalClock(config.Clock, "in-memory token store", "InMemoryTokenStoreConfig.Clock")
    if nil != clockErr {
        exception.Panic(exception.FromError(clockErr))
    }

    /* 0 is the unlimited ceiling */
    return &InMemoryTokenStore{
        clock:              clockInstance,
        maxEntries:         maxEntries.Value,
        entriesByToken:     make(map[string]tokenEntry),
        tokensByUser:       make(map[string]map[string]struct{}),
        generationsByUser:  make(map[string]map[string]uint64),
        sweepInterval:      sweepInterval.Value,
        sweepDisabled:      sweepInterval.Unlimited,
        maxIdentifierBytes: maxIdentifierBytes.Value,

        maxDeviceGenerations:      maxDeviceGenerations.Value,
        deviceRaiseSequenceByUser: make(map[string]map[string]uint64),

        incarnation: rand.Text(),
    }
}

type InMemoryTokenStore struct {
    clock              clockcontract.Clock
    maxEntries         int
    mutex              sync.RWMutex
    entriesByToken     map[string]tokenEntry
    tokensByUser       map[string]map[string]struct{}
    generationsByUser  map[string]map[string]uint64
    sweepInterval      time.Duration
    sweepDisabled      bool
    lastSweep          time.Time
    maxIdentifierBytes int

    /* 0 is unlimited; the sequence of each device counter's last raise orders the fold of the oldest one */
    maxDeviceGenerations      int
    deviceRaiseSequenceByUser map[string]map[string]uint64
    deviceRaiseSequence       uint64

    /* so a store at its ceiling does not walk every entry on each refused Put */
    earliestExpiry    time.Time
    revokedSinceSweep bool

    /* drawn once per store: the counters live in this process's memory, so a stateless token stamped by a previous process, or by another store, carries another incarnation and is revoked */
    incarnation string
}

func refuseNonUtf8TokenStoreUser(userIdentifier string) error {
    if false == utf8.ValidString(userIdentifier) {
        return exception.NewError(
            "token store user identifier must be valid UTF-8",
            map[string]any{"userLength": len(userIdentifier)},
            nil,
        )
    }

    return nil
}

const (
    claimsUserField = "Claims.UserIdentifier"

    claimsDeviceField = "Claims.DeviceIdentifier"

    revocationUserArgument = "userIdentifier"

    revocationOptionsDeviceField = "RevocationOptions.DeviceIdentifier"
)

/* a maxIdentifierBytes of 0 is the unlimited bound */
func refuseOversizedTokenStoreIdentifier(identifier string, field string, maxIdentifierBytes int) error {
    if 0 == maxIdentifierBytes || maxIdentifierBytes >= len(identifier) {
        return nil
    }

    return exception.NewError(
        "token store identifier is longer than the maximum",
        map[string]any{"field": field, "identifierLength": len(identifier), "maxIdentifierBytes": maxIdentifierBytes, "limit": inMemoryTokenStoreMaxIdentifierBytesRule.Name},
        nil,
    )
}

/* the device names a generation field as the user names its key, so it is refused by the user's rule */
func refuseNonUtf8TokenStoreDevice(deviceIdentifier string, field string) error {
    if false == utf8.ValidString(deviceIdentifier) {
        return exception.NewError(
            "token store device identifier must be valid UTF-8",
            map[string]any{"deviceLength": len(deviceIdentifier), "field": field},
            nil,
        )
    }

    return nil
}

func refuseDoneTokenStoreContext(runtimeInstance containercontract.Runtime, door string) error {
    contextErr := runtimeInstance.Context().Err()
    if nil == contextErr {
        return nil
    }

    return exception.NewError(
        "token store call refused, the caller's context is done",
        exceptioncontract.Context{"door": door},
        exception.MarkInfrastructureFailure(contextErr),
    )
}

const (
    revocationUserField = "user"

    revocationDeviceFieldPrefix = "device:"
)

func revocationField(deviceIdentifier string) string {
    if "" == deviceIdentifier {
        return revocationUserField
    }

    return revocationDeviceFieldPrefix + deviceIdentifier
}

type tokenEntry struct {
    claims     securitycontract.Claims
    generation securitycontract.RevocationGeneration
    expiresAt  time.Time
}

/* Put stores the claims under the ttl, refusing an absent one and one under a second by the ttl's name; unlimited stores with no expiry. The user and the device identifiers must be valid UTF-8, as the redis store asks. */
func (instance *InMemoryTokenStore) Put(
    runtimeInstance containercontract.Runtime,
    tokenString string,
    claims securitycontract.Claims,
    ttl bound.Duration,
) error {
    if runtimeErr := containercontract.RefuseNilRuntime(runtimeInstance, "security.InMemoryTokenStore.Put"); nil != runtimeErr {
        return runtimeErr
    }

    expiry, ttlErr := securitycontract.ResolveTokenTtl(ttl)
    if nil != ttlErr {
        return ttlErr
    }

    if utf8Err := refuseNonUtf8TokenStoreUser(claims.UserIdentifier); nil != utf8Err {
        return utf8Err
    }

    if utf8Err := refuseNonUtf8TokenStoreDevice(claims.DeviceIdentifier, claimsDeviceField); nil != utf8Err {
        return utf8Err
    }

    if lengthErr := refuseOversizedTokenStoreIdentifier(claims.UserIdentifier, claimsUserField, instance.maxIdentifierBytes); nil != lengthErr {
        return lengthErr
    }

    if lengthErr := refuseOversizedTokenStoreIdentifier(claims.DeviceIdentifier, claimsDeviceField, instance.maxIdentifierBytes); nil != lengthErr {
        return lengthErr
    }

    if doneErr := refuseDoneTokenStoreContext(runtimeInstance, "Put"); nil != doneErr {
        return doneErr
    }

    return instance.put(tokenString, claims, expiry)
}

func (instance *InMemoryTokenStore) Delete(runtimeInstance containercontract.Runtime, tokenString string) error {
    if runtimeErr := containercontract.RefuseNilRuntime(runtimeInstance, "security.InMemoryTokenStore.Delete"); nil != runtimeErr {
        return runtimeErr
    }

    if doneErr := refuseDoneTokenStoreContext(runtimeInstance, "Delete"); nil != doneErr {
        return doneErr
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.sweepWhenDueLocked(instance.clock.Now())

    if entry, found := instance.entriesByToken[tokenString]; true == found {
        instance.unindexLocked(entry.claims.UserIdentifier, tokenString)
        delete(instance.entriesByToken, tokenString)
    }

    return nil
}

func (instance *InMemoryTokenStore) DeleteByUser(runtimeInstance containercontract.Runtime, userIdentifier string) (int, error) {
    if runtimeErr := containercontract.RefuseNilRuntime(runtimeInstance, "security.InMemoryTokenStore.DeleteByUser"); nil != runtimeErr {
        return 0, runtimeErr
    }

    if utf8Err := refuseNonUtf8TokenStoreUser(userIdentifier); nil != utf8Err {
        return 0, utf8Err
    }

    if doneErr := refuseDoneTokenStoreContext(runtimeInstance, "DeleteByUser"); nil != doneErr {
        return 0, doneErr
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.sweepWhenDueLocked(instance.clock.Now())

    tokens, exists := instance.tokensByUser[userIdentifier]
    if false == exists {
        return 0, nil
    }

    removed := 0
    for tokenString := range tokens {
        delete(instance.entriesByToken, tokenString)
        removed++
    }

    delete(instance.tokensByUser, userIdentifier)

    return removed, nil
}

func (instance *InMemoryTokenStore) PurgeExpired(runtimeInstance containercontract.Runtime) (int, error) {
    if runtimeErr := containercontract.RefuseNilRuntime(runtimeInstance, "security.InMemoryTokenStore.PurgeExpired"); nil != runtimeErr {
        return 0, runtimeErr
    }

    if doneErr := refuseDoneTokenStoreContext(runtimeInstance, "PurgeExpired"); nil != doneErr {
        return 0, doneErr
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    return instance.purgeStoredTokensLocked(instance.clock.Now()), nil
}

func (instance *InMemoryTokenStore) sweepWhenDueLocked(now time.Time) {
    if true == instance.sweepDisabled {
        return
    }

    /* building the store reads no clock, so its first write sweeps over nothing and starts the interval */
    if elapsed := now.Sub(instance.lastSweep); 0 <= elapsed && elapsed < instance.sweepInterval {
        return
    }

    instance.purgeStoredTokensLocked(now)
}

func (instance *InMemoryTokenStore) purgeStoredTokensLocked(now time.Time) int {
    instance.lastSweep = now
    instance.revokedSinceSweep = false

    purged := 0
    for tokenString, entry := range instance.entriesByToken {
        if false == entry.expiresAt.IsZero() && true == now.After(entry.expiresAt) {
            instance.unindexLocked(entry.claims.UserIdentifier, tokenString)
            delete(instance.entriesByToken, tokenString)
            purged++
        }
    }

    for tokenString, entry := range instance.entriesByToken {
        if true == instance.isRevokedLocked(entry) {
            instance.unindexLocked(entry.claims.UserIdentifier, tokenString)
            delete(instance.entriesByToken, tokenString)
            purged++
        }
    }

    earliestExpiry := time.Time{}
    for _, entry := range instance.entriesByToken {
        if false == entry.expiresAt.IsZero() && (true == earliestExpiry.IsZero() || true == entry.expiresAt.Before(earliestExpiry)) {
            earliestExpiry = entry.expiresAt
        }
    }
    instance.earliestExpiry = earliestExpiry

    return purged
}

func (instance *InMemoryTokenStore) sweepCanFreeLocked(now time.Time) bool {
    if true == instance.revokedSinceSweep {
        return true
    }

    return false == instance.earliestExpiry.IsZero() && true == now.After(instance.earliestExpiry)
}

func cloneClaims(claims securitycontract.Claims) securitycontract.Claims {
    cloned := claims

    if nil != claims.Roles {
        cloned.Roles = append([]string{}, claims.Roles...)
    }

    if nil != claims.Scope {
        cloned.Scope = internal.CopyAnyMap(claims.Scope)
    }

    if nil != claims.Attributes {
        cloned.Attributes = internal.CopyAnyMap(claims.Attributes)
    }

    cloned.OriginatingActor = cloneActorData(claims.OriginatingActor)

    return cloned
}

/* a cyclic ActorData would recurse into a stack overflow no recover catches */
const maxActorImpersonationDepth = 10000

func cloneActorData(actor *securitycontract.ActorData) *securitycontract.ActorData {
    return cloneActorDataAtDepth(actor, 0)
}

func cloneActorDataAtDepth(actor *securitycontract.ActorData, depth int) *securitycontract.ActorData {
    if nil == actor {
        return nil
    }

    actorCopy := *actor
    if nil != actor.Roles {
        actorCopy.Roles = append([]string{}, actor.Roles...)
    }
    if nil != actor.Attributes {
        actorCopy.Attributes = internal.CopyStringMap(actor.Attributes)
    }

    if depth >= maxActorImpersonationDepth {
        actorCopy.Impersonator = nil

        return &actorCopy
    }

    actorCopy.Impersonator = cloneActorDataAtDepth(actor.Impersonator, depth+1)

    return &actorCopy
}

func (instance *InMemoryTokenStore) Lookup(
    runtimeInstance containercontract.Runtime,
    tokenString string,
) (securitycontract.Claims, bool, error) {
    if runtimeErr := containercontract.RefuseNilRuntime(runtimeInstance, "security.InMemoryTokenStore.Lookup"); nil != runtimeErr {
        return securitycontract.Claims{}, false, runtimeErr
    }

    if doneErr := refuseDoneTokenStoreContext(runtimeInstance, "Lookup"); nil != doneErr {
        return securitycontract.Claims{}, false, doneErr
    }

    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    entry, found := instance.entriesByToken[tokenString]
    if false == found {
        return securitycontract.Claims{}, false, nil
    }

    if false == entry.expiresAt.IsZero() && true == instance.clock.Now().After(entry.expiresAt) {
        return securitycontract.Claims{}, false, nil
    }

    if true == instance.isRevokedLocked(entry) {
        return securitycontract.Claims{}, false, nil
    }

    return cloneClaims(entry.claims), true, nil
}

/* RevokeAll raises the user's generation, or the device's alone under a DeviceIdentifier, under the store's lock, so every token stored or issued under the generation it passes is revoked, and answers the generation it left current. */
func (instance *InMemoryTokenStore) RevokeAll(
    runtimeInstance containercontract.Runtime,
    userIdentifier string,
    options securitycontract.RevocationOptions,
) (securitycontract.RevocationGeneration, error) {
    if runtimeErr := containercontract.RefuseNilRuntime(runtimeInstance, "security.InMemoryTokenStore.RevokeAll"); nil != runtimeErr {
        return securitycontract.RevocationGeneration{}, runtimeErr
    }

    if "" == userIdentifier {
        return securitycontract.RevocationGeneration{}, exception.NewError("token store revocation needs a user identifier", nil, nil)
    }

    if utf8Err := refuseNonUtf8TokenStoreUser(userIdentifier); nil != utf8Err {
        return securitycontract.RevocationGeneration{}, utf8Err
    }

    if utf8Err := refuseNonUtf8TokenStoreDevice(options.DeviceIdentifier, revocationOptionsDeviceField); nil != utf8Err {
        return securitycontract.RevocationGeneration{}, utf8Err
    }

    if lengthErr := refuseOversizedTokenStoreIdentifier(userIdentifier, revocationUserArgument, instance.maxIdentifierBytes); nil != lengthErr {
        return securitycontract.RevocationGeneration{}, lengthErr
    }

    if lengthErr := refuseOversizedTokenStoreIdentifier(options.DeviceIdentifier, revocationOptionsDeviceField, instance.maxIdentifierBytes); nil != lengthErr {
        return securitycontract.RevocationGeneration{}, lengthErr
    }

    if doneErr := refuseDoneTokenStoreContext(runtimeInstance, "RevokeAll"); nil != doneErr {
        return securitycontract.RevocationGeneration{}, doneErr
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.sweepWhenDueLocked(instance.clock.Now())

    generations, exists := instance.generationsByUser[userIdentifier]
    if false == exists {
        generations = make(map[string]uint64)
        instance.generationsByUser[userIdentifier] = generations
    }

    generations[revocationField(options.DeviceIdentifier)] += 1

    if "" != options.DeviceIdentifier {
        instance.recordDeviceRaiseLocked(userIdentifier, options.DeviceIdentifier, generations)
    }

    if 0 < len(instance.tokensByUser[userIdentifier]) {
        instance.revokedSinceSweep = true
    }

    return instance.revocationGenerationLocked(userIdentifier, options.DeviceIdentifier), nil
}

/* a device past MaxDeviceGenerations folds the oldest device counter into the user's, raising it: a dropped counter would start again from zero, so the fold revokes every token of the user rather than hand one back */
func (instance *InMemoryTokenStore) recordDeviceRaiseLocked(userIdentifier string, deviceIdentifier string, generations map[string]uint64) {
    sequences, exists := instance.deviceRaiseSequenceByUser[userIdentifier]
    if false == exists {
        sequences = make(map[string]uint64)
        instance.deviceRaiseSequenceByUser[userIdentifier] = sequences
    }

    instance.deviceRaiseSequence += 1
    sequences[deviceIdentifier] = instance.deviceRaiseSequence

    if 0 == instance.maxDeviceGenerations || len(sequences) <= instance.maxDeviceGenerations {
        return
    }

    oldestDevice := ""
    oldestSequence := uint64(0)
    for device, sequence := range sequences {
        if "" == oldestDevice || sequence < oldestSequence {
            oldestDevice = device
            oldestSequence = sequence
        }
    }

    delete(sequences, oldestDevice)
    delete(generations, revocationDeviceFieldPrefix+oldestDevice)
    generations[revocationUserField] += 1
}

func (instance *InMemoryTokenStore) RevocationGeneration(
    runtimeInstance containercontract.Runtime,
    userIdentifier string,
    options securitycontract.RevocationOptions,
) (securitycontract.RevocationGeneration, error) {
    if runtimeErr := containercontract.RefuseNilRuntime(runtimeInstance, "security.InMemoryTokenStore.RevocationGeneration"); nil != runtimeErr {
        return securitycontract.RevocationGeneration{}, runtimeErr
    }

    if doneErr := refuseDoneTokenStoreContext(runtimeInstance, "RevocationGeneration"); nil != doneErr {
        return securitycontract.RevocationGeneration{}, doneErr
    }

    instance.mutex.RLock()
    defer instance.mutex.RUnlock()

    return instance.revocationGenerationLocked(userIdentifier, options.DeviceIdentifier), nil
}

func (instance *InMemoryTokenStore) revocationGenerationLocked(userIdentifier string, deviceIdentifier string) securitycontract.RevocationGeneration {
    generations, exists := instance.generationsByUser[userIdentifier]
    if false == exists {
        return securitycontract.RevocationGeneration{Incarnation: instance.incarnation}
    }

    generation := securitycontract.RevocationGeneration{User: generations[revocationUserField], Incarnation: instance.incarnation}
    if "" != deviceIdentifier {
        generation.Device = generations[revocationDeviceFieldPrefix+deviceIdentifier]
    }

    return generation
}

func (instance *InMemoryTokenStore) isRevokedLocked(entry tokenEntry) bool {
    return entry.generation.RevokedBy(instance.revocationGenerationLocked(entry.claims.UserIdentifier, entry.claims.DeviceIdentifier))
}

func (instance *InMemoryTokenStore) put(tokenString string, claims securitycontract.Claims, ttl time.Duration) error {
    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    /* the generation is stamped under the insert's lock, so a RevokeAll cannot land between the stamp and the insert */
    now := instance.clock.Now()

    instance.sweepWhenDueLocked(now)

    claims.IssuedAt = now

    expiresAt := time.Time{}
    if 0 < ttl {
        expiresAt = now.Add(ttl)
    }

    existing, found := instance.entriesByToken[tokenString]
    if false == found {
        if fullErr := instance.refuseAtTheCeilingLocked(now); nil != fullErr {
            return fullErr
        }
    }

    if true == found && existing.claims.UserIdentifier != claims.UserIdentifier {
        instance.unindexLocked(existing.claims.UserIdentifier, tokenString)
    }

    instance.entriesByToken[tokenString] = tokenEntry{
        claims:     cloneClaims(claims),
        generation: instance.revocationGenerationLocked(claims.UserIdentifier, claims.DeviceIdentifier),
        expiresAt:  expiresAt,
    }
    instance.indexLocked(claims.UserIdentifier, tokenString)

    if false == expiresAt.IsZero() && (true == instance.earliestExpiry.IsZero() || true == expiresAt.Before(instance.earliestExpiry)) {
        instance.earliestExpiry = expiresAt
    }

    return nil
}

func (instance *InMemoryTokenStore) refuseAtTheCeilingLocked(now time.Time) error {
    if 0 == instance.maxEntries || len(instance.entriesByToken) < instance.maxEntries {
        return nil
    }

    if true == instance.sweepCanFreeLocked(now) {
        instance.purgeStoredTokensLocked(now)
    }

    if len(instance.entriesByToken) < instance.maxEntries {
        return nil
    }

    return exception.NewError(
        "the token store is full",
        exceptioncontract.Context{
            "field":      inMemoryTokenStoreMaxEntriesRule.Name,
            "maxEntries": instance.maxEntries,
        },
        exception.MarkInfrastructureFailure(ErrTokenStoreFull),
    )
}

func (instance *InMemoryTokenStore) indexLocked(userIdentifier string, tokenString string) {
    tokens, exists := instance.tokensByUser[userIdentifier]
    if false == exists {
        tokens = make(map[string]struct{})
        instance.tokensByUser[userIdentifier] = tokens
    }

    tokens[tokenString] = struct{}{}
}

func (instance *InMemoryTokenStore) unindexLocked(userIdentifier string, tokenString string) {
    tokens, exists := instance.tokensByUser[userIdentifier]
    if false == exists {
        return
    }

    delete(tokens, tokenString)
    if 0 == len(tokens) {
        delete(instance.tokensByUser, userIdentifier)
    }
}

var _ securitycontract.RevocableTokenStore = (*InMemoryTokenStore)(nil)
var _ securitycontract.GenerationRevocableTokenStore = (*InMemoryTokenStore)(nil)
