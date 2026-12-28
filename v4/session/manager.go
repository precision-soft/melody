package session

import (
    "context"
    "crypto/sha256"
    "encoding/hex"
    "errors"
    "sync"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/clock"
    clockcontract "github.com/precision-soft/melody/v4/clock/contract"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/container/runtime"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/logging"
    loggingcontract "github.com/precision-soft/melody/v4/logging/contract"
    sessioncontract "github.com/precision-soft/melody/v4/session/contract"
)

/* ErrSessionDeleted is the cause SaveSession carries for a session deleted while the request holding it ran; the session ended, the storage did not fail. */
var ErrSessionDeleted = errors.New("session was deleted")

/* ErrSessionUnavailable is in a firewall door's refusal chain when the request's session could not be loaded, answered 503 with reason session_unavailable. */
var ErrSessionUnavailable = errors.New("session unavailable")

/* ErrSessionRotated is the cause SaveSession carries, beside ErrSessionDeleted, for an id a rotation retired; the browser cookie is kept. */
var ErrSessionRotated = errors.New("session was rotated away")

/* ErrSessionAbsoluteLifetimeReached is the cause SaveSession carries, beside ErrSessionDeleted, for a session past ManagerConfig.AbsoluteLifetime. */
var ErrSessionAbsoluteLifetimeReached = errors.New("session reached its absolute lifetime")

/* ErrStorageFull is the cause a storage's Save carries, marked with exception.MarkInfrastructureFailure, when the storage holds its MaxSessions and the id is new: the store cannot take the session now and can later. */
var ErrStorageFull = errors.New("session storage is full")

/* ErrSessionValueTooLarge is the cause a storage's Save carries when the session's encoded values pass its MaxValueBytes; a refusal, never marked an infrastructure failure. */
var ErrSessionValueTooLarge = errors.New("the session value is past its size bound")

/* ErrStorageClosed is the cause every door of a closed storage carries. */
var ErrStorageClosed = errors.New("session storage is closed")

/* ErrSessionIdRequired is the cause a storage's door carries for an empty session id. */
var ErrSessionIdRequired = errors.New("session id is required")

/* ErrAdmittedSessionNotStored is the cause a storage's Admit carries for an id it does not hold, a lapsed one included. */
var ErrAdmittedSessionNotStored = errors.New("the session admitted is not stored")

/* a fixed number, since a map of locks would need a lock of its own to grow and prune */
const sessionStripeCount = 256

/* Manager holds the tombstones of deleted and rotated-away ids beside the storage it writes through. */
type Manager struct {
    storage            sessioncontract.Storage
    clock              clockcontract.Clock
    ttl                bound.Duration
    ownsStorage        bool
    slidingExpiry      bool
    touchInterval      time.Duration
    maxPerAccount      bound.Count
    maxSessionTtl      bound.Duration
    absoluteLifetime   bound.Resolved[time.Duration]
    tombstoneRetention time.Duration
    storageTimeout     bound.Resolved[time.Duration]
    /* one slot per stripe rather than a mutex, so the wait can be cut by the caller's context */
    sessionStripes [sessionStripeCount]chan struct{}
    /* held for a map read or write only, never across the storage */
    tombstoneMutex sync.Mutex
    deletedAtById  map[string]time.Time
    rotatedAwayIds map[string]bool
    buriedInOrder  []tombstone
}

type tombstone struct {
    sessionId string
    deletedAt time.Time
}

/* ManagerConfig is what a session manager declares beyond its storage; the zero value is the default. */
type ManagerConfig struct {
    /* Ttl is the lifetime of a stored session since its last write: 24h by default, at least 1s, unlimited for sessions that never lapse. */
    Ttl bound.Duration

    /* TombstoneRetention is how long a deleted id keeps refusing a write-back from a request that loaded it before the delete: 5m by default, at least 1s, unlimited refused. */
    TombstoneRetention bound.Duration

    /* StorageTimeout bounds every call the http kernel makes to the storage, 5s by default. */
    StorageTimeout bound.Duration

    /* Clock is where every instant of the tombstone record is read; nil is the system clock. */
    Clock clockcontract.Clock

    /* OwnsStorage closes the storage with the manager; off, CloseWithContext leaves it open for whoever built it. */
    OwnsStorage bool

    /* SlidingExpiry moves a stored session's expiry to now plus Ttl on a request that read it without changing it, at most once per TouchInterval; refused over an unlimited Ttl. */
    SlidingExpiry bool

    /* TouchInterval is half the resolved Ttl by default, at least 1s and below the Ttl; set with SlidingExpiry off is refused. */
    TouchInterval bound.Duration

    /* MaxSessionsPerAccount is DefaultMaxSessionsPerAccount when left out, bound.UnlimitedCount() for no cap; a sign-in past it ends the account's oldest. */
    MaxSessionsPerAccount bound.Count

    /* MaxSessionTtl is the longest lifetime SetSessionTtl gives one session, the Ttl when left out; lowered, it counts from an entry's last save or touch. */
    MaxSessionTtl bound.Duration

    /* AbsoluteLifetime ends a session this long after its sign-in, whatever its ttl. */
    AbsoluteLifetime bound.Duration
}

/* DefaultMaxSessionsPerAccount is how many sessions one account holds when ManagerConfig.MaxSessionsPerAccount is left out. */
const DefaultMaxSessionsPerAccount = 10

/* SessionKeyAccount is the key the manager stores a session's account under beside its values: Session takes it out of the values it answers, and SaveSession refuses a session whose values carry it. */
const SessionKeyAccount = "_account"

/* SessionKeyAdmissionPending marks the values of the save that precedes the session's admission. */
const SessionKeyAdmissionPending = "_admissionPending"

/* SessionKeyTtl is the key the manager stores a session's own ttl under beside its values, in bound's text form: Session takes it out of the values it answers, and SaveSession refuses a session whose values carry it. */
const SessionKeyTtl = "_ttl"

/* SessionKeyWrittenAt is the key the manager stores the instant of a session's last save or touch under. */
const SessionKeyWrittenAt = "_writtenAt"

/* SessionKeyStoredTtl is the key the manager stores the ttl of a session's last save or touch under, in bound's text form, the ttl a lowered Ttl or MaxSessionTtl clamps at load. */
const SessionKeyStoredTtl = "_storedTtl"

/* SessionKeySignedInAt is the key the manager stores the instant of a session's sign-in under. */
const SessionKeySignedInAt = "_signedInAt"

func reservedSessionKeys() []string {
    return []string{SessionKeyAccount, SessionKeyAdmissionPending, SessionKeyTtl, SessionKeyWrittenAt, SessionKeyStoredTtl, SessionKeySignedInAt}
}

func formatSessionInstant(instant time.Time) string {
    return instant.UTC().Format(time.RFC3339Nano)
}

func readSessionInstant(value any) (time.Time, bool) {
    text, isText := value.(string)
    if false == isText {
        return time.Time{}, false
    }

    instant, parseErr := time.Parse(time.RFC3339Nano, text)
    if nil != parseErr {
        return time.Time{}, false
    }

    return instant, true
}

/* SavedAccount answers the account a storage records an entry held under none under at Save: the account the values carry at SessionKeyAccount, or none when they also carry SessionKeyAdmissionPending. */
func SavedAccount(data map[string]any) string {
    if pending, _ := data[SessionKeyAdmissionPending].(bool); true == pending {
        return ""
    }

    account, _ := data[SessionKeyAccount].(string)

    return account
}

/* AdmittedValues answers the values Storage.Admit stores: a copy without SessionKeyAdmissionPending, and whether the values carried it. */
func AdmittedValues(data map[string]any) (map[string]any, bool) {
    if _, carried := data[SessionKeyAdmissionPending]; false == carried {
        return data, false
    }

    admitted := make(map[string]any, len(data))
    for key, value := range data {
        if SessionKeyAdmissionPending != key {
            admitted[key] = value
        }
    }

    return admitted, true
}

/* ShortenedValues answers the values Storage.Shorten stores: a copy carrying options.RecordedTtl at SessionKeyTtl and options.StoredTtl at SessionKeyStoredTtl, and whether that changed them; an absent ttl leaves its key as it is. */
func ShortenedValues(data map[string]any, options sessioncontract.ShortenOptions) (map[string]any, bool) {
    recorded := make(map[string]string, 2)
    if text, isText := durationText(options.RecordedTtl); true == isText {
        recorded[SessionKeyTtl] = text
    }

    if text, isText := durationText(options.StoredTtl); true == isText {
        recorded[SessionKeyStoredTtl] = text
    }

    return valuesRecording(data, recorded)
}

/* TouchedValues answers the values Storage.Touch stores when it moves the expiry: a copy carrying options.WrittenAt at SessionKeyWrittenAt and ttl at SessionKeyStoredTtl, and whether that changed them; a zero WrittenAt changes nothing. */
func TouchedValues(data map[string]any, ttl bound.Duration, options sessioncontract.TouchOptions) (map[string]any, bool) {
    if true == options.WrittenAt.IsZero() {
        return data, false
    }

    text, isText := durationText(ttl)
    if false == isText {
        return data, false
    }

    return valuesRecording(data, map[string]string{SessionKeyWrittenAt: formatSessionInstant(options.WrittenAt), SessionKeyStoredTtl: text})
}

func durationText(duration bound.Duration) (string, bool) {
    if true == duration.IsAbsent() {
        return "", false
    }

    text, marshalErr := duration.MarshalText()
    if nil != marshalErr {
        return "", false
    }

    return string(text), true
}

func valuesRecording(data map[string]any, recorded map[string]string) (map[string]any, bool) {
    changed := false
    for key, text := range recorded {
        if current, isText := data[key].(string); false == isText || current != text {
            changed = true

            break
        }
    }

    if false == changed {
        return data, false
    }

    rewritten := make(map[string]any, len(data)+len(recorded))
    for key, value := range data {
        rewritten[key] = value
    }

    for key, text := range recorded {
        rewritten[key] = text
    }

    return rewritten, true
}

var managerTouchIntervalRule = bound.Rule[time.Duration]{
    Name:    "ManagerConfig.TouchInterval",
    Minimum: bound.TtlMinimum,
}

var managerMaxSessionsPerAccountRule = bound.Rule[int]{
    Name:              "ManagerConfig.MaxSessionsPerAccount",
    Default:           DefaultMaxSessionsPerAccount,
    Minimum:           1,
    UnlimitedAdmitted: true,
}

var managerTtlRule = bound.Rule[time.Duration]{
    Name:              "ManagerConfig.Ttl",
    Default:           24 * time.Hour,
    Minimum:           bound.TtlMinimum,
    UnlimitedAdmitted: true,
}

var managerAbsoluteLifetimeRule = bound.Rule[time.Duration]{
    Name:             "ManagerConfig.AbsoluteLifetime",
    Minimum:          bound.TtlMinimum,
    DefaultUnlimited: true,
}

var managerTombstoneRetentionRule = bound.Rule[time.Duration]{
    Name:    "ManagerConfig.TombstoneRetention",
    Default: 5 * time.Minute,
    Minimum: bound.TtlMinimum,
}

/* DefaultStorageTimeout bounds every storage call when ManagerConfig.StorageTimeout is left out or a manager answers an absent bound. */
const DefaultStorageTimeout = 5 * time.Second

/* StorageTimeoutRule resolves ManagerConfig.StorageTimeout and judges every manager's StorageTimeout. */
func StorageTimeoutRule() bound.Rule[time.Duration] {
    return bound.Rule[time.Duration]{
        Name:              "ManagerConfig.StorageTimeout",
        Default:           DefaultStorageTimeout,
        Minimum:           bound.TimeoutMinimum,
        UnlimitedAdmitted: true,
    }
}

/* NewManager panics on a nil storage and on a field below its minimum, by name. */
func NewManager(storage sessioncontract.Storage, config ManagerConfig) *Manager {
    if true == exception.IsNil(storage) {
        exception.Panic(exception.NewError("session storage is nil", nil, nil))
    }

    ttl, ttlErr := bound.Resolve(config.Ttl, managerTtlRule)
    if nil != ttlErr {
        exception.Panic(exception.FromError(ttlErr))
    }

    tombstoneRetention, tombstoneRetentionErr := bound.Resolve(config.TombstoneRetention, managerTombstoneRetentionRule)
    if nil != tombstoneRetentionErr {
        exception.Panic(exception.FromError(tombstoneRetentionErr))
    }

    storageTimeout, storageTimeoutErr := bound.Resolve(config.StorageTimeout, StorageTimeoutRule())
    if nil != storageTimeoutErr {
        exception.Panic(exception.FromError(storageTimeoutErr))
    }

    clockInstance, clockErr := clock.ResolveOptionalClock(config.Clock, "session manager", "ManagerConfig.Clock")
    if nil != clockErr {
        exception.Panic(exception.FromError(clockErr))
    }

    touchInterval, touchIntervalErr := resolveTouchInterval(config, ttl)
    if nil != touchIntervalErr {
        exception.Panic(exception.FromError(touchIntervalErr))
    }

    maxPerAccount, maxPerAccountErr := bound.Resolve(config.MaxSessionsPerAccount, managerMaxSessionsPerAccountRule)
    if nil != maxPerAccountErr {
        exception.Panic(exception.FromError(maxPerAccountErr))
    }

    maxSessionTtl, maxSessionTtlErr := resolveMaxSessionTtl(config.MaxSessionTtl, ttl)
    if nil != maxSessionTtlErr {
        exception.Panic(exception.FromError(maxSessionTtlErr))
    }

    absoluteLifetime, absoluteLifetimeErr := resolveAbsoluteLifetime(config.AbsoluteLifetime, config.MaxSessionTtl, maxSessionTtl)
    if nil != absoluteLifetimeErr {
        exception.Panic(exception.FromError(absoluteLifetimeErr))
    }

    manager := &Manager{
        storage:            storage,
        maxSessionTtl:      maxSessionTtl,
        absoluteLifetime:   absoluteLifetime,
        clock:              clockInstance,
        ttl:                ttl.Limit(),
        ownsStorage:        config.OwnsStorage,
        slidingExpiry:      config.SlidingExpiry,
        touchInterval:      touchInterval,
        maxPerAccount:      maxPerAccount.Limit(),
        tombstoneRetention: tombstoneRetention.Value,
        storageTimeout:     storageTimeout,
        deletedAtById:      make(map[string]time.Time),
        rotatedAwayIds:     make(map[string]bool),
    }

    for index := range manager.sessionStripes {
        manager.sessionStripes[index] = make(chan struct{}, 1)
    }

    return manager
}

var managerMaxSessionTtlRule = bound.Rule[time.Duration]{
    Name:              "ManagerConfig.MaxSessionTtl",
    Minimum:           bound.TtlMinimum,
    UnlimitedAdmitted: true,
}

func resolveMaxSessionTtl(maxSessionTtl bound.Duration, ttl bound.Resolved[time.Duration]) (bound.Duration, error) {
    if true == maxSessionTtl.IsAbsent() {
        return ttl.Limit(), nil
    }

    resolved, resolveErr := bound.Resolve(maxSessionTtl, managerMaxSessionTtlRule)
    if nil != resolveErr {
        return bound.Duration{}, resolveErr
    }

    if true == resolved.Unlimited {
        return resolved.Limit(), nil
    }

    if true == ttl.Unlimited || resolved.Value < ttl.Value {
        return bound.Duration{}, exception.NewError(
            "the maximum session ttl is below the ttl",
            exceptioncontract.Context{"field": managerMaxSessionTtlRule.Name, "ttlField": managerTtlRule.Name},
            nil,
        )
    }

    return resolved.Limit(), nil
}

func resolveAbsoluteLifetime(absoluteLifetime bound.Duration, declaredMaxSessionTtl bound.Duration, maxSessionTtl bound.Duration) (bound.Resolved[time.Duration], error) {
    resolved, resolveErr := bound.Resolve(absoluteLifetime, managerAbsoluteLifetimeRule)
    if nil != resolveErr {
        return bound.Resolved[time.Duration]{}, resolveErr
    }

    if true == resolved.Unlimited || true == declaredMaxSessionTtl.IsAbsent() {
        return resolved, nil
    }

    if true == exceedsLimit(maxSessionTtl, resolved.Limit()) {
        return bound.Resolved[time.Duration]{}, exception.NewError(
            "the maximum session ttl is above the absolute lifetime",
            exceptioncontract.Context{"field": managerMaxSessionTtlRule.Name, "lifetimeField": managerAbsoluteLifetimeRule.Name},
            nil,
        )
    }

    return resolved, nil
}

func (instance *Manager) lifetimeRemaining(account string, signedInAt time.Time, hasSignedInAt bool) (time.Duration, bool) {
    if true == instance.absoluteLifetime.Unlimited || "" == account || false == hasSignedInAt {
        return 0, false
    }

    return signedInAt.Add(instance.absoluteLifetime.Value).Sub(instance.clock.Now()), true
}

/* cutToRemaining answers the ttl cut to what is left of a bound, at least the storage's one second */
func cutToRemaining(ttl bound.Duration, remaining time.Duration) bound.Duration {
    if remaining < bound.TtlMinimum {
        remaining = bound.TtlMinimum
    }

    if ttlValue, isBounded := ttl.Value(); true == isBounded && ttlValue <= remaining {
        return ttl
    }

    return bound.Of(remaining)
}

func exceedsLimit(ttl bound.Duration, maximum bound.Duration) bool {
    if true == maximum.IsUnlimited() {
        return false
    }

    if true == ttl.IsUnlimited() {
        return true
    }

    ttlValue, _ := ttl.Value()
    maximumValue, _ := maximum.Value()

    return ttlValue > maximumValue
}

/* storedSessionTtl reads the ttl an entry carries at SessionKeyTtl: absent when it carries none or one that does not read as a ttl, the maximum when it carries a longer one, answering then that it clamped. */
func (instance *Manager) storedSessionTtl(data map[string]any) (bound.Duration, bool) {
    text, isText := data[SessionKeyTtl].(string)
    if false == isText {
        return bound.Duration{}, false
    }

    var stored bound.Duration
    if unmarshalErr := stored.UnmarshalText([]byte(text)); nil != unmarshalErr || true == stored.IsAbsent() {
        return bound.Duration{}, false
    }

    if _, ttlErr := sessioncontract.ResolveTtl(stored); nil != ttlErr {
        return bound.Duration{}, false
    }

    if true == exceedsLimit(stored, instance.maxSessionTtl) {
        return instance.maxSessionTtl, true
    }

    return stored, false
}

/* storedTtlCeiling answers the ttl an entry is held to now, its own or the manager's, and whether the ttl of its last save or touch is longer; an entry without that key counts as stored under the ttl it is held to. */
func (instance *Manager) storedTtlCeiling(data map[string]any, ownTtl bound.Duration) (bound.Duration, bool) {
    ceiling := ownTtl
    if true == ceiling.IsAbsent() {
        ceiling = instance.ttl
    }

    text, isText := data[SessionKeyStoredTtl].(string)
    if false == isText {
        return ceiling, false
    }

    var stored bound.Duration
    if unmarshalErr := stored.UnmarshalText([]byte(text)); nil != unmarshalErr || true == stored.IsAbsent() {
        return ceiling, false
    }

    return ceiling, exceedsLimit(stored, ceiling)
}

/* touchIntervalOf caps the manager's touch interval at half the session's own ttl and at half the ttl the touch hands the storage, so a session shorter than the interval, or in the last part of its absolute lifetime, still slides */
func (instance *Manager) touchIntervalOf(sessionInstance sessioncontract.Session, touchTtl bound.Duration) time.Duration {
    interval := instance.touchInterval

    if concreteSession, isConcrete := sessionInstance.(*Session); true == isConcrete {
        if ttlValue, isBounded := concreteSession.Ttl().Value(); true == isBounded && ttlValue/2 < interval {
            interval = ttlValue / 2
        }
    }

    if ttlValue, isBounded := touchTtl.Value(); true == isBounded && ttlValue/2 < interval {
        interval = ttlValue / 2
    }

    return interval
}

func (instance *Manager) sessionTtlOf(sessionInstance sessioncontract.Session) bound.Duration {
    if concreteSession, isConcrete := sessionInstance.(*Session); true == isConcrete {
        if ttl := concreteSession.Ttl(); false == ttl.IsAbsent() {
            return ttl
        }
    }

    return instance.ttl
}

/* SetSessionTtl gives the session a lifetime of its own, a "remember me" sign-in; see .documentation/package/SESSION.md. */
func (instance *Manager) SetSessionTtl(sessionInstance sessioncontract.Session, ttl bound.Duration) error {
    if true == exception.IsNil(sessionInstance) {
        return exception.NewError("session is nil in set session ttl", nil, nil)
    }

    if refusalErr := refuseUnavailableSession(sessionInstance, "SetSessionTtl"); nil != refusalErr {
        return refusalErr
    }

    concreteSession, isConcrete := sessionInstance.(*Session)
    if false == isConcrete {
        return exception.NewError(
            "the session ttl is set on a session the session manager did not answer",
            exceptioncontract.Context{"door": "session.Manager.SetSessionTtl"},
            nil,
        )
    }

    if false == ttl.IsAbsent() {
        if _, ttlErr := sessioncontract.ResolveTtl(ttl); nil != ttlErr {
            return ttlErr
        }

        if true == exceedsLimit(ttl, instance.maxSessionTtl) {
            return exception.NewError(
                "the session ttl is above the maximum session ttl",
                exceptioncontract.Context{
                    "field":        sessioncontract.TtlRule().Name,
                    "value":        ttl.String(),
                    "maximum":      instance.maxSessionTtl.String(),
                    "maximumField": managerMaxSessionTtlRule.Name,
                },
                nil,
            )
        }
    }

    concreteSession.recordTtl(ttl)

    return nil
}

func resolveTouchInterval(config ManagerConfig, ttl bound.Resolved[time.Duration]) (time.Duration, error) {
    if false == config.SlidingExpiry {
        if false == config.TouchInterval.IsAbsent() {
            return 0, exception.NewError(
                "the touch interval is set with sliding expiry off",
                exceptioncontract.Context{"field": managerTouchIntervalRule.Name, "requires": "ManagerConfig.SlidingExpiry"},
                nil,
            )
        }

        return 0, nil
    }

    if true == ttl.Unlimited {
        return 0, exception.NewError(
            "sliding expiry has nothing to slide under an unlimited ttl",
            exceptioncontract.Context{"field": "ManagerConfig.SlidingExpiry", "ttlField": managerTtlRule.Name},
            nil,
        )
    }

    if true == config.TouchInterval.IsAbsent() {
        return ttl.Value / 2, nil
    }

    touchInterval, touchIntervalErr := bound.Resolve(config.TouchInterval, managerTouchIntervalRule)
    if nil != touchIntervalErr {
        return 0, touchIntervalErr
    }

    /* at the ttl or past it every live entry is too fresh to touch, so sliding would never write */
    if ttl.Value <= touchInterval.Value {
        return 0, exception.NewError(
            "the touch interval is not below the ttl",
            exceptioncontract.Context{"field": managerTouchIntervalRule.Name, "ttlField": managerTtlRule.Name},
            nil,
        )
    }

    return touchInterval.Value, nil
}

/* StorageTimeout answers the bound resolved at construction. */
func (instance *Manager) StorageTimeout() bound.Duration {
    return instance.storageTimeout.Limit()
}

/* ResolveStorageTimeout judges a declared bound by StorageTimeoutRule: absent is the default, a refused bound an error naming the field. */
func ResolveStorageTimeout(manager sessioncontract.Manager) (bound.Resolved[time.Duration], error) {
    if true == exception.IsNil(manager) {
        return bound.Resolved[time.Duration]{}, exception.NewError("session manager is nil", nil, nil)
    }

    return bound.Resolve(manager.StorageTimeout(), StorageTimeoutRule())
}

/* Session answers the stored session, nil when the id names none; a storage error is handed on with the mark the storage gave it, and marked with exception.MarkInfrastructureFailure when the runtime's context ended. */
func (instance *Manager) Session(runtimeInstance containercontract.Runtime, sessionId string) (sessioncontract.Session, error) {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "session.Manager.Session"); nil != nilErr {
        return nil, nilErr
    }

    if nilErr := refuseScopelessRuntime(runtimeInstance); nil != nilErr {
        return nil, nilErr
    }

    ctx := runtimeInstance.Context()

    if false == isValidSessionId(sessionId) {
        return nil, nil
    }

    if nil != ctx.Err() {
        return nil, contextEndedError(ctx, "Session", sessionId)
    }

    loadedAt := instance.clock.Now()
    loadResult, err := instance.storage.Load(runtimeInstance, sessionId, sessioncontract.LoadOptions{})
    if nil != err {
        return nil, storageFailure(
            runtimeInstance,
            "could not load the session",
            map[string]any{
                "sessionReference": sessionIdLogReference(sessionId),
            },
            err,
        )
    }

    if false == loadResult.Found {
        return nil, nil
    }

    data := loadResult.Values
    if nil == data {
        data = make(map[string]any)
    }

    account, _ := data[SessionKeyAccount].(string)
    pending, _ := data[SessionKeyAdmissionPending].(bool)
    ttl, ttlClamped := instance.storedSessionTtl(data)
    ceiling, storedTtlExceeds := instance.storedTtlCeiling(data, ttl)
    clamped := true == ttlClamped || true == storedTtlExceeds
    writtenAt, hasWrittenAt := readSessionInstant(data[SessionKeyWrittenAt])
    signedInAt, hasSignedInAt := readSessionInstant(data[SessionKeySignedInAt])
    for _, reservedKey := range reservedSessionKeys() {
        delete(data, reservedKey)
    }

    lifetimeLeft, lifetimeBounds := instance.lifetimeRemaining(account, signedInAt, hasSignedInAt)
    if true == lifetimeBounds && 0 >= lifetimeLeft {
        instance.endSessionAtRead(runtimeInstance, sessionId, account, "the session reached its absolute lifetime")

        return nil, nil
    }

    /* an entry whose request ended between its save and its admission is admitted at its next save or read */
    admissionRecovered := "" != account && true == pending

    var clampedUntil time.Time
    if true == clamped {
        shortenTo := ceiling
        maximum, _ := ceiling.Value()
        clampedUntil = instance.clock.Now().Add(maximum)
        if true == hasWrittenAt {
            /* cut to the maximum itself, so an instant ahead of this clock never lengthens the entry */
            clampLeft := writtenAt.Add(maximum).Sub(instance.clock.Now())
            if 0 >= clampLeft {
                instance.endSessionAtRead(runtimeInstance, sessionId, account, "the session ended at the lowered maximum session ttl")

                return nil, nil
            }

            shortenTo = cutToRemaining(ceiling, clampLeft)
            if true == writtenAt.Add(maximum).Before(clampedUntil) {
                clampedUntil = writtenAt.Add(maximum)
            }
        }

        if true == lifetimeBounds {
            shortenTo = cutToRemaining(shortenTo, lifetimeLeft)
        }

        /* ttl is absent on the manager's own ttl, so the shorten gives such an entry no ttl of its own */
        instance.shortenClampedSession(runtimeInstance, sessionId, shortenTo, sessioncontract.ShortenOptions{RecordedTtl: ttl, StoredTtl: ceiling})
    }

    return &Session{
        id:                 sessionId,
        values:             data,
        modified:           false,
        cleared:            false,
        account:            account,
        admissionOwed:      admissionRecovered,
        admissionRecovered: admissionRecovered,
        ttl:                ttl,
        signedInAt:         signedInAt,
        hasSignedInAt:      hasSignedInAt,
        clampedUntil:       clampedUntil,
        hasClampedUntil:    clamped,
        storedAsOf:         loadedAt,
    }, nil
}

/* endSessionAtRead removes and buries a session that is over, so a request holding a copy cannot write it back; a failed removal is a warning, since the read answers no session all the same and the next read tries again */
func (instance *Manager) endSessionAtRead(runtimeInstance containercontract.Runtime, sessionId string, account string, message string) {
    deleteErr := instance.deleteSessionRecordingCause(runtimeInstance, sessionId, "")

    logger, loggerErr := runtime.FromRuntime[loggingcontract.Logger](runtimeInstance, logging.ServiceLogger)
    if nil != loggerErr || true == exception.IsNil(logger) {
        return
    }

    logContext := exceptioncontract.Context{"sessionReference": sessionIdLogReference(sessionId)}
    if "" != account {
        logContext["accountReference"] = sessionIdLogReference(account)
    }

    if nil != deleteErr {
        logger.Warning(message+" and could not be removed", exception.LogContext(deleteErr, exception.LogContextOptions{Extra: logContext}))

        return
    }

    logger.Info(message, logContext)
}

/* not marked modified, so a request that only reads the session saves nothing */
func (instance *Manager) shortenClampedSession(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.ShortenOptions) {
    _, shortenErr := instance.storage.Shorten(runtimeInstance, sessionId, ttl, options)
    if nil == shortenErr {
        return
    }

    if logger, loggerErr := runtime.FromRuntime[loggingcontract.Logger](runtimeInstance, logging.ServiceLogger); nil == loggerErr && false == exception.IsNil(logger) {
        logger.Warning(
            "could not shorten the session to the maximum session ttl",
            exception.LogContext(
                shortenErr,
                exception.LogContextOptions{Extra: exceptioncontract.Context{"sessionReference": sessionIdLogReference(sessionId)}},
            ),
        )
    }
}

/* NewSession answers a session under an id the storage does not hold; a probe error keeps the storage's mark, and 128 held ids in a row is an unmarked error. */
func (instance *Manager) NewSession(runtimeInstance containercontract.Runtime) (sessioncontract.Session, error) {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "session.Manager.NewSession"); nil != nilErr {
        return nil, nilErr
    }

    if nilErr := refuseScopelessRuntime(runtimeInstance); nil != nilErr {
        return nil, nilErr
    }

    sessionId, mintErr := instance.uniqueSessionId(runtimeInstance, "NewSession")
    if nil != mintErr {
        return nil, mintErr
    }

    return &Session{
        id:       sessionId,
        values:   make(map[string]any),
        modified: false,
        cleared:  false,
        minted:   true,
    }, nil
}

/* RegenerateSession answers the values under a fresh id, marked modified, removes the previous entry and latches the session passed in cleared; a buried id is refused before anything is stored. */
func (instance *Manager) RegenerateSession(runtimeInstance containercontract.Runtime, sessionInstance sessioncontract.Session) (sessioncontract.Session, error) {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "session.Manager.RegenerateSession"); nil != nilErr {
        return nil, nilErr
    }

    if nilErr := refuseScopelessRuntime(runtimeInstance); nil != nilErr {
        return nil, nilErr
    }

    if true == exception.IsNil(sessionInstance) {
        return nil, exception.NewError("session is nil in regenerate session", nil, nil)
    }

    /* refused before the mint probe, so no id is minted for an identity the storage cannot hold */
    if refusalErr := refuseUnavailableSession(sessionInstance, "RegenerateSession"); nil != refusalErr {
        return nil, refusalErr
    }

    previousId := sessionInstance.Id()
    if false == isValidSessionId(previousId) {
        return nil, exception.NewError(
            "session id is invalid in regenerate session",
            map[string]any{
                "sessionReference": sessionIdLogReference(previousId),
            },
            nil,
        )
    }

    if endedErr := instance.refuseEndedPastRetention(runtimeInstance, sessionInstance, "rotated"); nil != endedErr {
        return nil, endedErr
    }

    values := sessionInstance.All()

    account := ""
    var ttl bound.Duration
    var signedInAt time.Time
    hasSignedInAt := false
    if concreteSession, isConcrete := sessionInstance.(*Session); true == isConcrete {
        account = concreteSession.accountOf()
        ttl = concreteSession.Ttl()
        signedInAt, hasSignedInAt = concreteSession.SignedInAt()
    }

    /* minted before the previous entry is removed, so a probe outage leaves the session in use intact */
    rotatedId, mintErr := instance.uniqueSessionId(runtimeInstance, "RegenerateSession")
    if nil != mintErr {
        return nil, exception.NewError(
            "session id could not be minted in regenerate session",
            map[string]any{
                "sessionReference": sessionIdLogReference(previousId),
            },
            mintErr,
        )
    }

    /* a session this manager minted and never stored has no entry to remove and no copy to bury, only the place a rotation reserved for it to hand on */
    concreteSession, isConcrete := sessionInstance.(*Session)
    placeReserved := false
    if false == isConcrete || false == concreteSession.isMinted() || true == concreteSession.holdsReservedPlace() {
        /* checked, removed and buried in one critical section, so a request that loaded it can neither write it back nor rotate it again */
        deleteErr := instance.deleteSessionRecordingCause(runtimeInstance, previousId, rotatedId)
        if nil != deleteErr {
            return nil, deleteErr
        }

        placeReserved = true
    }

    /* latched cleared only once the entry is gone, so a failed delete leaves a usable session */
    sessionInstance.Clear()

    /* the retired id left its account's index at its delete, so the rotated one owes the place it gave up */
    return &Session{
        id:            rotatedId,
        values:        values,
        modified:      true,
        cleared:       false,
        minted:        true,
        placeReserved: placeReserved,
        account:       account,
        admissionOwed: "" != account,
        ttl:           ttl,
        signedInAt:    signedInAt,
        hasSignedInAt: hasSignedInAt,
    }, nil
}

/* SaveSession stores the session under its id, holding the id's stripe across the storage's Save; a context that ends during the wait answers an infrastructure failure. */
func (instance *Manager) SaveSession(runtimeInstance containercontract.Runtime, sessionInstance sessioncontract.Session) error {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "session.Manager.SaveSession"); nil != nilErr {
        return nilErr
    }

    if nilErr := refuseScopelessRuntime(runtimeInstance); nil != nilErr {
        return nilErr
    }

    ctx := runtimeInstance.Context()

    /* a typed-nil session would panic in the snapshot below, inside the response path's recovery defer */
    if true == exception.IsNil(sessionInstance) {
        return exception.NewError("session is nil in save session", nil, nil)
    }

    if refusalErr := refuseUnavailableSession(sessionInstance, "SaveSession"); nil != refusalErr {
        return refusalErr
    }

    /* one snapshot pairs the branch decision with the values it acts on, so a concurrent Clear cannot land between the reads */
    values, sessionModified, sessionCleared := Snapshot(sessionInstance)

    if true == sessionCleared {
        /* a session this manager minted and never stored has no entry to remove and no copy to bury, only a reserved place to free */
        if true == StoresNothing(sessionInstance) {
            return nil
        }

        return instance.DeleteSession(runtimeInstance, sessionInstance.Id())
    }

    if false == sessionModified {
        return nil
    }

    sessionId := sessionInstance.Id()
    if false == isValidSessionId(sessionId) {
        return exception.NewError(
            "session id is invalid in save session",
            map[string]any{
                "sessionReference": sessionIdLogReference(sessionId),
            },
            nil,
        )
    }

    for _, reservedKey := range reservedSessionKeys() {
        if _, carriesReserved := values[reservedKey]; true == carriesReserved {
            return exception.NewError(
                "the session value is reserved for the session manager",
                map[string]any{
                    "sessionReference": sessionIdLogReference(sessionId),
                    "key":              reservedKey,
                },
                nil,
            )
        }
    }

    concreteSession, isConcrete := sessionInstance.(*Session)

    account := ""
    if true == isConcrete {
        account = concreteSession.accountOf()
    }

    var signedInAt time.Time
    hasSignedInAt := false
    if "" != account {
        signedInAt, hasSignedInAt = concreteSession.SignedInAt()
        /* an account stored without a sign-in instant is bound from this save */
        if false == hasSignedInAt {
            signedInAt, hasSignedInAt = instance.clock.Now(), true
            concreteSession.recordSignIn(signedInAt)
        }
    }

    lifetimeLeft, lifetimeBounds := instance.lifetimeRemaining(account, signedInAt, hasSignedInAt)
    if true == lifetimeBounds && 0 >= lifetimeLeft {
        return instance.endSessionAtSave(runtimeInstance, sessionId)
    }

    /* a recovered admission runs before the write, so an id ended meanwhile is never counted again; when it fails, the write still runs marked, so a fence's answer is the one returned */
    var recoveredAdmitErr error
    if "" != account && true == concreteSession.recoversAdmission() {
        recoveredAdmitErr = instance.admitStored(runtimeInstance, sessionId, account)
        if nil == recoveredAdmitErr {
            concreteSession.settleAdmission()
        }

        /* an entry that lapsed since the load is stored again by this write, and the admission still owed runs after it */
        if true == exception.ChainIs(recoveredAdmitErr, ErrAdmittedSessionNotStored) {
            recoveredAdmitErr = nil
        }
    }

    sessionTtl := instance.sessionTtlOf(sessionInstance)
    if true == lifetimeBounds {
        sessionTtl = cutToRemaining(sessionTtl, lifetimeLeft)
    }

    if true == isConcrete {
        if ownTtl := concreteSession.Ttl(); false == ownTtl.IsAbsent() {
            ownTtlText, _ := ownTtl.MarshalText()
            values[SessionKeyTtl] = string(ownTtlText)
        }
    }

    values[SessionKeyWrittenAt] = formatSessionInstant(instance.clock.Now())
    if storedTtlText, isText := durationText(sessionTtl); true == isText {
        values[SessionKeyStoredTtl] = storedTtlText
    }

    if true == hasSignedInAt {
        values[SessionKeySignedInAt] = formatSessionInstant(signedInAt)
    }

    if "" != account {
        values[SessionKeyAccount] = account

        if true == concreteSession.owesAdmission() {
            values[SessionKeyAdmissionPending] = true
        }
    }

    /* Storage.Save is a blind upsert, so the tombstone check and the write are one critical section */
    acquiredRelease, stripeErr := instance.acquireSessionStripe(ctx, "SaveSession", sessionId)
    if nil != stripeErr {
        return stripeErr
    }

    /* deferred as well, so a storage that panics does not keep the stripe */
    stripeHeld := true
    release := func() {
        if true == stripeHeld {
            stripeHeld = false
            acquiredRelease()
        }
    }
    defer release()

    if refusalErr := instance.buriedIdRefusal(sessionId, "saved again"); nil != refusalErr {
        return refusalErr
    }

    /* asked after the tombstone, so a deletion on this instance is caught by one or the other */
    if endedErr := instance.refuseEndedPastRetention(runtimeInstance, sessionInstance, "saved again"); nil != endedErr {
        return endedErr
    }

    savedAt := instance.clock.Now()
    saveErr := instance.storage.Save(runtimeInstance, sessionId, values, sessionTtl, sessioncontract.SaveOptions{})

    if true == isConcrete {
        if nil == saveErr {
            concreteSession.markStored(savedAt)
            concreteSession.recordStoredTtl(sessionTtl)
        } else {
            concreteSession.markSaveFailed()
        }
    }

    /* released before the admission, which takes the stripes of the ids it ends */
    release()

    if nil != saveErr {
        return storageFailure(
            runtimeInstance,
            "could not save the session",
            map[string]any{
                "sessionReference": sessionIdLogReference(sessionId),
            },
            saveErr,
        )
    }

    if nil != recoveredAdmitErr {
        return recoveredAdmitErr
    }

    if true == isConcrete && "" != account && true == concreteSession.owesAdmission() {
        if admitErr := instance.admitStored(runtimeInstance, sessionId, account); nil != admitErr {
            return admitErr
        }

        concreteSession.settleAdmission()
    }

    return nil
}

func (instance *Manager) SlidingExpiry() bool {
    return instance.slidingExpiry
}

func (instance *Manager) TouchSession(runtimeInstance containercontract.Runtime, sessionInstance sessioncontract.Session) (bool, error) {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "session.Manager.TouchSession"); nil != nilErr {
        return false, nilErr
    }

    if nilErr := refuseScopelessRuntime(runtimeInstance); nil != nilErr {
        return false, nilErr
    }

    if true == exception.IsNil(sessionInstance) {
        return false, exception.NewError("session is nil in touch session", nil, nil)
    }

    if _, isUnavailable := SessionUnavailableCause(sessionInstance); true == isUnavailable {
        return false, nil
    }

    _, sessionModified, sessionCleared := Snapshot(sessionInstance)
    if true == sessionModified || true == sessionCleared {
        return false, nil
    }

    if concreteSession, isConcrete := sessionInstance.(*Session); true == isConcrete && true == concreteSession.isMinted() {
        return false, nil
    }

    sessionId := sessionInstance.Id()
    if false == isValidSessionId(sessionId) {
        return false, nil
    }

    /* no stripe: Touch never creates an entry, so it cannot bring back an id a removal took */
    if tombstoned, _ := instance.tombstoneStateOf(sessionId); true == tombstoned {
        return false, nil
    }

    ctx := runtimeInstance.Context()
    if nil != ctx.Err() {
        return false, contextEndedError(ctx, "TouchSession", sessionId)
    }

    concreteSession, isConcrete := sessionInstance.(*Session)

    /* an entry whose request ended between its save and its admission is admitted by a read that changed nothing, sliding or not */
    if true == isConcrete && "" != concreteSession.accountOf() && true == concreteSession.recoversAdmission() {
        if admitErr := instance.admitStored(runtimeInstance, sessionId, concreteSession.accountOf()); nil != admitErr {
            /* an entry gone since the load has nothing to touch */
            if true == exception.ChainIs(admitErr, ErrAdmittedSessionNotStored) {
                return false, nil
            }

            return false, admitErr
        }

        concreteSession.settleAdmission()
    }

    if false == instance.slidingExpiry {
        return false, nil
    }

    touchTtl := instance.sessionTtlOf(sessionInstance)
    var remainderCut bound.Duration
    if true == isConcrete {
        signedInAt, hasSignedInAt := concreteSession.SignedInAt()
        lifetimeLeft, lifetimeBounds := instance.lifetimeRemaining(concreteSession.accountOf(), signedInAt, hasSignedInAt)
        if true == lifetimeBounds {
            if 0 >= lifetimeLeft {
                return false, nil
            }

            if cutTtl := cutToRemaining(touchTtl, lifetimeLeft); cutTtl != touchTtl {
                touchTtl = cutTtl
                remainderCut = cutTtl
            }
        }

        /* the shorten a load under a lowered maximum made is not undone by the touch of the same copy */
        if clampedUntil, isClamped := concreteSession.clampEnd(); true == isClamped {
            clampLeft := clampedUntil.Sub(instance.clock.Now())
            if 0 >= clampLeft {
                return false, nil
            }

            if cutTtl := cutToRemaining(touchTtl, clampLeft); cutTtl != touchTtl {
                touchTtl = cutTtl
                remainderCut = cutTtl
            }
        }
    }

    wrote, touchErr := instance.storage.Touch(runtimeInstance, sessionId, touchTtl, sessioncontract.TouchOptions{WrittenAt: instance.clock.Now(), Interval: bound.Of(instance.touchIntervalOf(sessionInstance, remainderCut))})
    if nil != touchErr {
        return false, storageFailure(
            runtimeInstance,
            "could not touch the session",
            map[string]any{
                "sessionReference": sessionIdLogReference(sessionId),
            },
            touchErr,
        )
    }

    if true == wrote && true == isConcrete {
        concreteSession.recordStoredTtl(touchTtl)
    }

    return wrote, nil
}

/* AdmitSession buries each session it ends past MaxSessionsPerAccount. */
func (instance *Manager) AdmitSession(runtimeInstance containercontract.Runtime, sessionInstance sessioncontract.Session, account string) error {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "session.Manager.AdmitSession"); nil != nilErr {
        return nilErr
    }

    if nilErr := refuseScopelessRuntime(runtimeInstance); nil != nilErr {
        return nilErr
    }

    if true == exception.IsNil(sessionInstance) {
        return exception.NewError("session is nil in admit session", nil, nil)
    }

    if refusalErr := refuseUnavailableSession(sessionInstance, "AdmitSession"); nil != refusalErr {
        return refusalErr
    }

    if "" == account {
        return exception.NewError("the account is empty in admit session", exceptioncontract.Context{"argument": "account"}, nil)
    }

    /* the save of a cleared session deletes it, so an admission over it would answer nil for a session that is gone */
    if _, _, sessionCleared := Snapshot(sessionInstance); true == sessionCleared {
        return exception.NewError(
            "session was cleared and cannot be admitted",
            exceptioncontract.Context{"sessionReference": sessionIdLogReference(sessionInstance.Id())},
            ErrSessionDeleted,
        )
    }

    concreteSession, isConcrete := sessionInstance.(*Session)
    if true == isConcrete {
        /* the save it triggers stores the entry before the index names it, and admits it; every sign-in starts a new absolute lifetime */
        concreteSession.recordAccount(account)
        concreteSession.recordSignIn(instance.clock.Now())

        return instance.SaveSession(runtimeInstance, sessionInstance)
    }

    if saveErr := instance.SaveSession(runtimeInstance, sessionInstance); nil != saveErr {
        return saveErr
    }

    return instance.admitStored(runtimeInstance, sessionInstance.Id(), account)
}

func (instance *Manager) admitStored(runtimeInstance containercontract.Runtime, sessionId string, account string) error {
    ctx := runtimeInstance.Context()
    if nil != ctx.Err() {
        return contextEndedError(ctx, "AdmitSession", sessionId)
    }

    admission, admitErr := instance.storage.Admit(
        runtimeInstance,
        sessionId,
        account,
        sessioncontract.AdmitOptions{Limit: instance.maxPerAccount, Retention: bound.Of(instance.tombstoneRetention)},
    )

    /* an id the storage answered removed is fenced even beside an error, so a request holding it cannot write it back */
    fenceErr := instance.fenceEvictedSessions(runtimeInstance, admission.EvictedIds)

    if nil != admitErr {
        return storageFailure(
            runtimeInstance,
            "could not admit the session",
            map[string]any{
                "sessionReference": sessionIdLogReference(sessionId),
                "accountReference": sessionIdLogReference(account),
            },
            admitErr,
        )
    }

    if 0 < admission.EvictedCount {
        if logger, loggerErr := runtime.FromRuntime[loggingcontract.Logger](runtimeInstance, logging.ServiceLogger); nil == loggerErr && false == exception.IsNil(logger) {
            logger.Info(
                "the sign-in ended the account's oldest sessions past its cap",
                loggingcontract.Context{
                    "accountReference": sessionIdLogReference(account),
                    "ended":            admission.EvictedCount,
                },
            )
        }
    }

    return fenceErr
}

/* fenceEvictedSessions buries each id, then removes it again under its stripe: a save that passed its tombstone check before the burial has landed by then, and a later one is refused */
func (instance *Manager) fenceEvictedSessions(runtimeInstance containercontract.Runtime, evictedIds []string) error {
    if 0 == len(evictedIds) {
        return nil
    }

    fenceRuntime, releaseFenceRuntime := instance.burialRuntime(runtimeInstance)
    defer releaseFenceRuntime()

    fenceErrs := make([]error, 0)

    for _, evictedId := range evictedIds {
        instance.buryTombstone(evictedId)

        release, stripeErr := instance.acquireSessionStripe(fenceRuntime.Context(), "AdmitSession", evictedId)
        if nil != stripeErr {
            fenceErrs = append(fenceErrs, stripeErr)

            continue
        }

        deleteErr := instance.storage.Delete(fenceRuntime, evictedId, sessioncontract.DeleteOptions{Retention: bound.Of(instance.tombstoneRetention)})
        release()

        if nil != deleteErr {
            fenceErrs = append(fenceErrs, storageFailure(
                fenceRuntime,
                "could not remove an ended session again",
                map[string]any{
                    "sessionReference": sessionIdLogReference(evictedId),
                },
                deleteErr,
            ))
        }
    }

    return errors.Join(fenceErrs...)
}

/* DeleteSession removes the session and buries its id under the id's stripe; after a failed removal one bounded read, past the caller's cancellation, decides the burial. */
func (instance *Manager) DeleteSession(runtimeInstance containercontract.Runtime, sessionId string) error {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "session.Manager.DeleteSession"); nil != nilErr {
        return nilErr
    }

    if nilErr := refuseScopelessRuntime(runtimeInstance); nil != nilErr {
        return nilErr
    }

    return instance.deleteSessionRecordingCause(runtimeInstance, sessionId, "")
}

/* a rotation names the id it hands the place to, so a capped storage reserves the place for it */
func (instance *Manager) deleteSessionRecordingCause(runtimeInstance containercontract.Runtime, sessionId string, replacedBy string) error {
    ctx := runtimeInstance.Context()
    rotated := "" != replacedBy

    if false == isValidSessionId(sessionId) {
        return exception.NewError(
            "session id is invalid in delete session",
            map[string]any{
                "sessionReference": sessionIdLogReference(sessionId),
            },
            nil,
        )
    }

    door := "DeleteSession"
    if true == rotated {
        door = "RegenerateSession"
    }

    release, stripeErr := instance.acquireSessionStripe(ctx, door, sessionId)
    if nil != stripeErr {
        return stripeErr
    }
    defer release()

    /* a copy loaded before a logout or a rotation cannot mint a fresh id carrying the identity the burial ended */
    if true == rotated {
        if refusalErr := instance.buriedIdRefusal(sessionId, "rotated"); nil != refusalErr {
            return refusalErr
        }
    }

    return instance.removeAndBuryLocked(runtimeInstance, sessionId, replacedBy)
}

/* endSessionAtSave asks the tombstone first, so a copy of an id a rotation retired answers rotated and its burial keeps that cause; any other buried id is past its lifetime all the same, so every later stale copy is answered as the first */
func (instance *Manager) endSessionAtSave(runtimeInstance containercontract.Runtime, sessionId string) error {
    release, stripeErr := instance.acquireSessionStripe(runtimeInstance.Context(), "SaveSession", sessionId)
    if nil != stripeErr {
        return stripeErr
    }
    defer release()

    if refusalErr := instance.buriedIdRefusal(sessionId, "saved again"); nil != refusalErr {
        if true == exception.ChainIs(refusalErr, ErrSessionRotated) {
            return refusalErr
        }

        return lifetimeReachedAtSave(sessionId)
    }

    if deleteErr := instance.removeAndBuryLocked(runtimeInstance, sessionId, ""); nil != deleteErr {
        return deleteErr
    }

    return lifetimeReachedAtSave(sessionId)
}

func lifetimeReachedAtSave(sessionId string) error {
    return exception.NewError(
        "session reached its absolute lifetime and cannot be saved again",
        map[string]any{
            "sessionReference": sessionIdLogReference(sessionId),
        },
        errors.Join(ErrSessionDeleted, ErrSessionAbsoluteLifetimeReached),
    )
}

/* the session lock is held */
func (instance *Manager) removeAndBuryLocked(runtimeInstance containercontract.Runtime, sessionId string, replacedBy string) error {
    rotated := "" != replacedBy
    deleteErr := instance.storage.Delete(runtimeInstance, sessionId, sessioncontract.DeleteOptions{Rotated: rotated, ReplacedBy: replacedBy, Retention: bound.Of(instance.tombstoneRetention)})

    /* a burial over a surviving entry would read as a logout on the next save, so a failed removal is buried only when a fresh read says the entry went */
    removed := nil == deleteErr
    if nil != deleteErr {
        /* outlives the context that may have cut the removal, and is bounded, since the stripe is held across it */
        removed = instance.entryWentAfterFailedRemoval(runtimeInstance, sessionId)

        /* the storage's fence refused the rotation of an id another instance ended, so the burial takes the fence's cause */
        if true == exception.ChainIs(deleteErr, ErrSessionDeleted) {
            rotated = exception.ChainIs(deleteErr, ErrSessionRotated)
        }
    }

    /* every id gone after the removal is buried, a lapsed or evicted one too, so a held copy cannot write the ended session back */
    if true == removed {
        if true == rotated {
            instance.buryRotationTombstone(sessionId)
        } else {
            instance.buryTombstone(sessionId)
        }
    }

    if nil != deleteErr {
        return storageFailure(
            runtimeInstance,
            "could not delete the session",
            map[string]any{
                "sessionReference": sessionIdLogReference(sessionId),
            },
            deleteErr,
        )
    }

    return nil
}

/* refuseEndedPastRetention refuses a session held longer than a deleted id is remembered, a stream's, whose entry is gone: only its absence still says it was ended. A shorter hold costs no read, its tombstone standing. */
func (instance *Manager) refuseEndedPastRetention(runtimeInstance containercontract.Runtime, sessionInstance sessioncontract.Session, attempt string) error {
    concreteSession, isConcrete := sessionInstance.(*Session)
    if false == isConcrete {
        return nil
    }

    storedAsOf := concreteSession.lastKnownStored()
    /* a clock stepped back says nothing of how long the session was held */
    heldFor := instance.clock.Now().Sub(storedAsOf)
    if true == storedAsOf.IsZero() || (0 <= heldFor && instance.tombstoneRetention > heldFor) {
        return nil
    }

    sessionReference := sessionIdLogReference(concreteSession.Id())
    loadResult, loadErr := instance.storage.Load(runtimeInstance, concreteSession.Id(), sessioncontract.LoadOptions{})
    if nil != loadErr {
        return storageFailure(runtimeInstance, "could not load the session", map[string]any{"sessionReference": sessionReference}, loadErr)
    }

    if true == loadResult.Found {
        return nil
    }

    /* a tombstone still standing knows why the entry went */
    if refusalErr := instance.buriedIdRefusal(concreteSession.Id(), attempt); nil != refusalErr {
        return refusalErr
    }

    return exception.NewError(
        "session is no longer stored and cannot be "+attempt,
        map[string]any{"sessionReference": sessionReference},
        ErrSessionDeleted,
    )
}

func (instance *Manager) buriedIdRefusal(sessionId string, attempt string) error {
    tombstoned, rotatedAway := instance.tombstoneStateOf(sessionId)
    if false == tombstoned {
        return nil
    }

    if true == rotatedAway {
        return exception.NewError(
            "session was rotated away and cannot be "+attempt,
            map[string]any{
                "sessionReference": sessionIdLogReference(sessionId),
            },
            errors.Join(ErrSessionDeleted, ErrSessionRotated),
        )
    }

    return exception.NewError(
        "session was deleted and cannot be "+attempt,
        map[string]any{
            "sessionReference": sessionIdLogReference(sessionId),
        },
        ErrSessionDeleted,
    )
}

func sessionIdLogReference(sessionId string) string {
    digest := sha256.Sum256([]byte(sessionId))

    return hex.EncodeToString(digest[:])[:16]
}

func contextEndedError(ctx context.Context, door string, sessionId string) error {
    errorContext := map[string]any{
        "door": door,
    }

    if "" != sessionId {
        errorContext["sessionReference"] = sessionIdLogReference(sessionId)
    }

    return exception.NewError(
        "the session operation was cut by its context",
        errorContext,
        exception.MarkInfrastructureFailure(ctx.Err()),
    )
}

/* storageFailure hands the storage's error on as it came, its mark included, and marks it only when the runtime's context ended, since a storage answers a cancelled call with the bare context error */
func storageFailure(runtimeInstance containercontract.Runtime, message string, errorContext map[string]any, cause error) error {
    if nil != runtimeInstance.Context().Err() && false == exception.ChainIs(cause, ErrSessionDeleted) {
        return exception.NewError(message, errorContext, exception.MarkInfrastructureFailure(cause))
    }

    return exception.NewError(message, errorContext, cause)
}

func (instance *Manager) acquireSessionStripe(ctx context.Context, door string, sessionId string) (func(), error) {
    /* asked first, since a select with both cases ready picks either */
    if nil != ctx.Err() {
        return nil, contextEndedError(ctx, door, sessionId)
    }

    stripe := instance.sessionStripeOf(sessionId)

    select {
    case stripe <- struct{}{}:
        /* the slot and the ended context can be ready together, and the select may have picked the slot */
        if nil != ctx.Err() {
            endedErr := contextEndedError(ctx, door, sessionId)
            <-stripe

            return nil, endedErr
        }

        return func() { <-stripe }, nil
    case <-ctx.Done():
        return nil, contextEndedError(ctx, door, sessionId)
    }
}

func (instance *Manager) entryWentAfterFailedRemoval(runtimeInstance containercontract.Runtime, sessionId string) bool {
    burialRuntime, releaseBurialRuntime := instance.burialRuntime(runtimeInstance)
    defer releaseBurialRuntime()

    loadResult, readErr := instance.storage.Load(burialRuntime, sessionId, sessioncontract.LoadOptions{})

    return nil == readErr && false == loadResult.Found
}

/* the burial read derives a runtime over the caller's scope, which a runtime of another implementation may not carry */
func refuseScopelessRuntime(runtimeInstance containercontract.Runtime) error {
    if true == exception.IsNil(runtimeInstance.Scope()) {
        return exception.NewError(
            "the runtime carries no scope",
            exceptioncontract.Context{"argument": "runtimeInstance"},
            nil,
        )
    }

    return nil
}

/* burialRuntime keeps the caller's scope and kind over its context detached from the caller's cancellation and bounded by StorageTimeout */
func (instance *Manager) burialRuntime(runtimeInstance containercontract.Runtime) (containercontract.Runtime, context.CancelFunc) {
    detached := context.WithoutCancel(runtimeInstance.Context())

    if true == instance.storageTimeout.Unlimited {
        return runtime.WithContext(runtimeInstance, detached), func() {}
    }

    bounded, cancel := context.WithTimeout(detached, instance.storageTimeout.Value)

    return runtime.WithContext(runtimeInstance, bounded), cancel
}

func (instance *Manager) sessionStripeOf(sessionId string) chan struct{} {
    hash := uint32(2166136261)

    for index := 0; index < len(sessionId); index++ {
        hash = hash ^ uint32(sessionId[index])
        hash = hash * 16777619
    }

    return instance.sessionStripes[hash%sessionStripeCount]
}

/* CloseWithContext closes the storage the manager owns under the teardown's deadline. */
func (instance *Manager) CloseWithContext(closeContext context.Context) error {
    if false == instance.ownsStorage {
        return nil
    }

    return instance.storage.CloseWithContext(closeContext)
}

func (instance *Manager) buryTombstone(sessionId string) {
    instance.buryTombstoneAt(sessionId, instance.clock.Now())
}

func (instance *Manager) buryRotationTombstone(sessionId string) {
    instance.buryRotationTombstoneAt(sessionId, instance.clock.Now())
}

/* every burial is held for the same window, so the lapsed ones are a prefix of the queue */
func (instance *Manager) buryTombstoneAt(sessionId string, deletedAt time.Time) {
    instance.buryTombstoneRecordingCause(sessionId, deletedAt, false)
}

func (instance *Manager) buryRotationTombstoneAt(sessionId string, deletedAt time.Time) {
    instance.buryTombstoneRecordingCause(sessionId, deletedAt, true)
}

func (instance *Manager) buryTombstoneRecordingCause(sessionId string, deletedAt time.Time, rotated bool) {
    instance.tombstoneMutex.Lock()
    defer instance.tombstoneMutex.Unlock()

    instance.pruneLapsedTombstonesLocked(deletedAt)

    instance.deletedAtById[sessionId] = deletedAt

    /* an id buried again inside its window takes the cause of the current burial */
    if true == rotated {
        instance.rotatedAwayIds[sessionId] = true
    } else {
        delete(instance.rotatedAwayIds, sessionId)
    }

    instance.buriedInOrder = append(
        instance.buriedInOrder,
        tombstone{sessionId: sessionId, deletedAt: deletedAt},
    )
}

func (instance *Manager) pruneLapsedTombstonesLocked(now time.Time) {
    lapsedUntil := 0

    for _, buried := range instance.buriedInOrder {
        if instance.tombstoneRetention > now.Sub(buried.deletedAt) {
            break
        }

        /* an id buried twice has two queue entries and one record, so the record is removed only for the burial that wrote it */
        deletedAt, exists := instance.deletedAtById[buried.sessionId]
        if true == exists && true == deletedAt.Equal(buried.deletedAt) {
            delete(instance.deletedAtById, buried.sessionId)
            delete(instance.rotatedAwayIds, buried.sessionId)
        }

        lapsedUntil = lapsedUntil + 1
    }

    if 0 < lapsedUntil {
        instance.buriedInOrder = instance.buriedInOrder[lapsedUntil:]
    }
}

func (instance *Manager) tombstoneStateOf(sessionId string) (bool, bool) {
    instance.tombstoneMutex.Lock()
    defer instance.tombstoneMutex.Unlock()

    if false == instance.isTombstonedLocked(sessionId) {
        return false, false
    }

    return true, instance.wasRotatedAwayLocked(sessionId)
}

/* meaningful only for an id isTombstonedLocked reported; the record lock is held */
func (instance *Manager) wasRotatedAwayLocked(sessionId string) bool {
    return instance.rotatedAwayIds[sessionId]
}

func (instance *Manager) isTombstonedLocked(sessionId string) bool {
    deletedAt, exists := instance.deletedAtById[sessionId]
    if false == exists {
        return false
    }

    return instance.tombstoneRetention > instance.clock.Now().Sub(deletedAt)
}

func (instance *Manager) uniqueSessionId(runtimeInstance containercontract.Runtime, door string) (string, error) {
    ctx := runtimeInstance.Context()

    maxAttempts := 128

    for attempt := 0; attempt < maxAttempts; attempt++ {
        if nil != ctx.Err() {
            return "", contextEndedError(ctx, door, "")
        }

        candidateId := generateSessionId()

        loadResult, err := instance.storage.Load(runtimeInstance, candidateId, sessioncontract.LoadOptions{})
        if nil != err {
            return "", storageFailure(runtimeInstance, "could not probe a session id", nil, err)
        }

        if true == loadResult.Found {
            continue
        }

        return candidateId, nil
    }

    return "", exception.NewError(
        "could not generate unique session id",
        map[string]any{
            "attempts": maxAttempts,
        },
        nil,
    )
}

var _ sessioncontract.Manager = (*Manager)(nil)
