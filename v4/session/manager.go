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
    "github.com/precision-soft/melody/v4/internal"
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

/* a fixed number, since a map of locks would need a lock of its own to grow and prune */
const sessionStripeCount = 256

/* Manager holds the tombstones of deleted and rotated-away ids beside the storage it writes through. */
type Manager struct {
    storage sessioncontract.Storage
    clock              clockcontract.Clock
    ttl                bound.Duration
    ownsStorage        bool
    slidingExpiry      bool
    touchInterval      time.Duration
    maxPerAccount      bound.Count
    maxSessionTtl      bound.Duration
    tombstoneRetention time.Duration
    storageTimeout     bound.Resolved[time.Duration]
    /* one slot per stripe rather than a mutex, so the wait can be cut by the caller's context */
    sessionStripes [sessionStripeCount]chan struct{}
    /* held for a map read or write only, never across the storage */
    tombstoneMutex sync.Mutex
    deletedAtById  map[string]time.Time
    rotatedAwayIds map[string]bool
    buriedInOrder []tombstone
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

    /* StorageTimeout bounds every call the http kernel makes to the storage, the load, the mint after a miss and the rotation on the request's context, the save and the delete detached from it, and the read after a failed removal: 5s by default, at least 1ms, unlimited for no bound; the bound is cooperative. */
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

    /* MaxSessionTtl is the longest lifetime SetSessionTtl gives one session, a "remember me" sign-in: the Ttl when left out, so no session outlives the Ttl until it is set; at least the Ttl, unlimited admitted. */
    MaxSessionTtl bound.Duration
}

/* DefaultMaxSessionsPerAccount is how many sessions one account holds when ManagerConfig.MaxSessionsPerAccount is left out. */
const DefaultMaxSessionsPerAccount = 10

/* SessionKeyAccount is the key the manager stores a session's account under beside its values: Session takes it out of the values it answers, and SaveSession refuses a session whose values carry it. */
const SessionKeyAccount = "_account"

/* SessionKeyAdmissionPending marks the values of the save that precedes the session's admission, so a storage leaves the entry out of its account's index until Admit records it; Session takes it out of the values it answers, and SaveSession refuses a session whose values carry it. */
const SessionKeyAdmissionPending = "_admissionPending"

/* SessionKeyTtl is the key the manager stores a session's own ttl under beside its values, in bound's text form: Session takes it out of the values it answers, and SaveSession refuses a session whose values carry it. */
const SessionKeyTtl = "_ttl"

/* SavedAccount answers the account a storage records an entry held under none under at Save: the account the values carry at SessionKeyAccount, or none when they also carry SessionKeyAdmissionPending. */
func SavedAccount(data map[string]any) string {
    if pending, _ := data[SessionKeyAdmissionPending].(bool); true == pending {
        return ""
    }

    account, _ := data[SessionKeyAccount].(string)

    return account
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
    if true == internal.IsNilInterface(storage) {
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

    manager := &Manager{
        storage:            storage,
        maxSessionTtl:      maxSessionTtl,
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

/* touchIntervalOf caps the manager's touch interval at half the session's own ttl, so a session shorter than the interval still slides */
func (instance *Manager) touchIntervalOf(sessionInstance sessioncontract.Session) time.Duration {
    concreteSession, isConcrete := sessionInstance.(*Session)
    if false == isConcrete {
        return instance.touchInterval
    }

    ttlValue, isBounded := concreteSession.Ttl().Value()
    if false == isBounded {
        return instance.touchInterval
    }

    if half := ttlValue / 2; half < instance.touchInterval {
        return half
    }

    return instance.touchInterval
}

func (instance *Manager) sessionTtlOf(sessionInstance sessioncontract.Session) bound.Duration {
    if concreteSession, isConcrete := sessionInstance.(*Session); true == isConcrete {
        if ttl := concreteSession.Ttl(); false == ttl.IsAbsent() {
            return ttl
        }
    }

    return instance.ttl
}

/* SetSessionTtl gives the session a lifetime of its own, a "remember me" sign-in: persisted with the entry, never among its values, used by every save and touch and carried across a rotation; absent goes back to the manager's Ttl. The ttl is judged by the storage ttl rule and refused past MaxSessionTtl; the session is marked modified, so the response stores it and its cookie's Max-Age follows the ttl. A session the manager did not answer, an unavailable one and a nil one are refused. */
func (instance *Manager) SetSessionTtl(sessionInstance sessioncontract.Session, ttl bound.Duration) error {
    if true == internal.IsNilInterface(sessionInstance) {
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
    if true == internal.IsNilInterface(manager) {
        return bound.Resolved[time.Duration]{}, exception.NewError("session manager is nil", nil, nil)
    }

    return bound.Resolve(manager.StorageTimeout(), StorageTimeoutRule())
}

/* Session answers the stored session, nil when the id names none; a storage outage carries exception.MarkInfrastructureFailure. */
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

    data, exists, err := instance.storage.Load(runtimeInstance, sessionId)
    if nil != err {
        return nil, exception.NewError(
            "could not load the session",
            map[string]any{
                "sessionReference": sessionIdLogReference(sessionId),
            },
            exception.MarkInfrastructureFailure(err),
        )
    }

    if false == exists {
        return nil, nil
    }

    if nil == data {
        data = make(map[string]any)
    }

    account, _ := data[SessionKeyAccount].(string)
    pending, _ := data[SessionKeyAdmissionPending].(bool)
    ttl, ttlClamped := instance.storedSessionTtl(data)
    delete(data, SessionKeyAccount)
    delete(data, SessionKeyAdmissionPending)
    delete(data, SessionKeyTtl)

    /* an entry whose request ended between its save and its admission is admitted at its next save */
    admissionRecovered := "" != account && true == pending

    if true == ttlClamped {
        instance.shortenClampedSession(runtimeInstance, sessionId, ttl)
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
    }, nil
}

/* shortenClampedSession brings the stored expiry under a lowered maximum without marking the session modified, so a request that only reads it saves nothing; a failure is a warning, the session's ttl staying clamped and the next shorten or save landing it. */
func (instance *Manager) shortenClampedSession(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration) {
    _, shortenErr := instance.storage.Shorten(runtimeInstance, sessionId, ttl)
    if nil == shortenErr {
        return
    }

    if logger, loggerErr := runtime.FromRuntime[loggingcontract.Logger](runtimeInstance, logging.ServiceLogger); nil == loggerErr && false == internal.IsNilInterface(logger) {
        logger.Warning(
            "could not shorten the session to the maximum session ttl",
            exception.LogContext(
                shortenErr,
                exception.LogContextOptions{Extra: exceptioncontract.Context{"sessionReference": sessionIdLogReference(sessionId)}},
            ),
        )
    }
}

/* NewSession answers a session under an id the storage does not hold; a probe outage is marked as an infrastructure failure, and 128 held ids in a row is an unmarked error. */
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

    if true == internal.IsNilInterface(sessionInstance) {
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

    values := sessionInstance.All()

    account := ""
    var ttl bound.Duration
    if concreteSession, isConcrete := sessionInstance.(*Session); true == isConcrete {
        account = concreteSession.accountOf()
        ttl = concreteSession.Ttl()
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

    /* a session this manager minted and never stored has no entry to remove and no copy to bury */
    concreteSession, isConcrete := sessionInstance.(*Session)
    if false == isConcrete || false == concreteSession.isMinted() {
        /* checked, removed and buried in one critical section, so a request that loaded it can neither write it back nor rotate it again */
        deleteErr := instance.deleteSessionRecordingCause(runtimeInstance, previousId, true)
        if nil != deleteErr {
            return nil, deleteErr
        }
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
        account:       account,
        admissionOwed: "" != account,
        ttl:           ttl,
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
    if true == internal.IsNilInterface(sessionInstance) {
        return exception.NewError("session is nil in save session", nil, nil)
    }

    if refusalErr := refuseUnavailableSession(sessionInstance, "SaveSession"); nil != refusalErr {
        return refusalErr
    }

    /* one snapshot pairs the branch decision with the values it acts on, so a concurrent Clear cannot land between the reads */
    values, sessionModified, sessionCleared := Snapshot(sessionInstance)

    if true == sessionCleared {
        /* a session this manager minted and never stored has no entry to remove and no copy to bury */
        if concreteSession, isConcrete := sessionInstance.(*Session); true == isConcrete && true == concreteSession.isMinted() {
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

    for _, reservedKey := range []string{SessionKeyAccount, SessionKeyAdmissionPending, SessionKeyTtl} {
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

    /* a recovered admission runs before the write, so an id ended meanwhile is never counted again; when it fails, the write still runs marked, so a fence's answer is the one returned */
    var recoveredAdmitErr error
    if "" != account && true == concreteSession.recoversAdmission() {
        recoveredAdmitErr = instance.admitStored(runtimeInstance, sessionId, account)
        if nil == recoveredAdmitErr {
            concreteSession.settleAdmission()
        }
    }

    sessionTtl := instance.sessionTtlOf(sessionInstance)
    if true == isConcrete {
        if ownTtl := concreteSession.Ttl(); false == ownTtl.IsAbsent() {
            ownTtlText, _ := ownTtl.MarshalText()
            values[SessionKeyTtl] = string(ownTtlText)
        }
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

    saveErr := instance.storage.Save(runtimeInstance, sessionId, values, sessionTtl)

    /* once a save was attempted the id may be stored, so a later rotation removes and buries it */
    if true == isConcrete {
        concreteSession.markStored()
    }

    /* released before the admission, which takes the stripes of the ids it ends */
    release()

    if nil != saveErr {
        /* the storage's fence is an answer about the session, not an outage */
        if true == exception.ChainIs(saveErr, ErrSessionDeleted) {
            return exception.NewError(
                "could not save the session",
                map[string]any{
                    "sessionReference": sessionIdLogReference(sessionId),
                },
                saveErr,
            )
        }

        return exception.NewError(
            "could not save the session",
            map[string]any{
                "sessionReference": sessionIdLogReference(sessionId),
            },
            exception.MarkInfrastructureFailure(saveErr),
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

    if true == internal.IsNilInterface(sessionInstance) {
        return false, exception.NewError("session is nil in touch session", nil, nil)
    }

    if false == instance.slidingExpiry {
        return false, nil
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

    wrote, touchErr := instance.storage.Touch(runtimeInstance, sessionId, instance.sessionTtlOf(sessionInstance), instance.touchIntervalOf(sessionInstance))
    if nil != touchErr {
        return false, exception.NewError(
            "could not touch the session",
            map[string]any{
                "sessionReference": sessionIdLogReference(sessionId),
            },
            exception.MarkInfrastructureFailure(touchErr),
        )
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

    if true == internal.IsNilInterface(sessionInstance) {
        return exception.NewError("session is nil in admit session", nil, nil)
    }

    if refusalErr := refuseUnavailableSession(sessionInstance, "AdmitSession"); nil != refusalErr {
        return refusalErr
    }

    if "" == account {
        return exception.NewError("the account is empty in admit session", exceptioncontract.Context{"argument": "account"}, nil)
    }

    concreteSession, isConcrete := sessionInstance.(*Session)
    if true == isConcrete {
        /* the save it triggers stores the entry before the index names it, and admits it */
        concreteSession.recordAccount(account)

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
        return exception.NewError(
            "could not admit the session",
            map[string]any{
                "sessionReference": sessionIdLogReference(sessionId),
                "accountReference": sessionIdLogReference(account),
            },
            exception.MarkInfrastructureFailure(admitErr),
        )
    }

    if 0 < admission.EvictedCount {
        if logger, loggerErr := runtime.FromRuntime[loggingcontract.Logger](runtimeInstance, logging.ServiceLogger); nil == loggerErr && false == internal.IsNilInterface(logger) {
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
            fenceErrs = append(fenceErrs, exception.NewError(
                "could not remove an ended session again",
                map[string]any{
                    "sessionReference": sessionIdLogReference(evictedId),
                },
                exception.MarkInfrastructureFailure(deleteErr),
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

    return instance.deleteSessionRecordingCause(runtimeInstance, sessionId, false)
}

func (instance *Manager) deleteSessionRecordingCause(runtimeInstance containercontract.Runtime, sessionId string, rotated bool) error {
    ctx := runtimeInstance.Context()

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

    deleteErr := instance.storage.Delete(runtimeInstance, sessionId, sessioncontract.DeleteOptions{Rotated: rotated, Retention: bound.Of(instance.tombstoneRetention)})

    /* a burial over a surviving entry would read as a logout on the next save, so a failed removal is buried only when a fresh read says the entry went */
    removed := nil == deleteErr
    if nil != deleteErr {
        /* outlives the context that may have cut the removal, and is bounded, since the stripe is held across it */
        removed = instance.entryWentAfterFailedRemoval(runtimeInstance, sessionId)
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
        return exception.NewError(
            "could not delete the session",
            map[string]any{
                "sessionReference": sessionIdLogReference(sessionId),
            },
            exception.MarkInfrastructureFailure(deleteErr),
        )
    }

    return nil
}

/* the session lock is held */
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

    _, stillHeld, readErr := instance.storage.Load(burialRuntime, sessionId)

    return nil == readErr && false == stillHeld
}

/* the burial read derives a runtime over the caller's scope, which a runtime of another implementation may not carry */
func refuseScopelessRuntime(runtimeInstance containercontract.Runtime) error {
    if true == internal.IsNilInterface(runtimeInstance.Scope()) {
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

        _, exists, err := instance.storage.Load(runtimeInstance, candidateId)
        if nil != err {
            return "", exception.NewError("could not probe a session id", nil, exception.MarkInfrastructureFailure(err))
        }

        if true == exists {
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
