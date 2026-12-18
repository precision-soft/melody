package session

import (
    "context"
    "sync"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/clock"
    clockcontract "github.com/precision-soft/melody/v4/clock/contract"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/internal"
    sessioncontract "github.com/precision-soft/melody/v4/session/contract"
)

/* InMemoryStorageConfig is what the in-process storage declares at construction; the zero value is the default. */
type InMemoryStorageConfig struct {
    /* CleanupInterval is how often lapsed sessions are swept: 1m by default, at least 1ms, unlimited refused. */
    CleanupInterval bound.Duration

    /* MaxSessions bounds the sessions held at once: 100,000 when left out, at least 1, unlimited admitted; at the ceiling a new id is refused. */
    MaxSessions bound.Count

    /* Clock is where every expiry instant is read; nil is the system clock, and the comparison is monotonic where the clock is. */
    Clock clockcontract.Clock
}

var inMemoryStorageCleanupIntervalRule = bound.Rule[time.Duration]{
    Name:    "InMemoryStorageConfig.CleanupInterval",
    Default: time.Minute,
    Minimum: bound.TimeoutMinimum,
}

/* DefaultMaxSessions is how many sessions a storage holds when its MaxSessions is left out. */
const DefaultMaxSessions = 100_000

var inMemoryStorageMaxSessionsRule = bound.Rule[int]{
    Name:              "InMemoryStorageConfig.MaxSessions",
    Default:           DefaultMaxSessions,
    Minimum:           1,
    UnlimitedAdmitted: true,
}

/* NewInMemoryStorage panics on a field below its minimum, by name, and starts the cleanup goroutine CloseWithContext stops. */
func NewInMemoryStorage(config InMemoryStorageConfig) *InMemoryStorage {
    cleanupInterval, cleanupIntervalErr := bound.Resolve(config.CleanupInterval, inMemoryStorageCleanupIntervalRule)
    if nil != cleanupIntervalErr {
        exception.Panic(exception.FromError(cleanupIntervalErr))
    }

    maxSessions, maxSessionsErr := bound.Resolve(config.MaxSessions, inMemoryStorageMaxSessionsRule)
    if nil != maxSessionsErr {
        exception.Panic(exception.FromError(maxSessionsErr))
    }

    clockInstance, clockErr := clock.ResolveOptionalClock(config.Clock, "session in-memory storage", "InMemoryStorageConfig.Clock")
    if nil != clockErr {
        exception.Panic(exception.FromError(clockErr))
    }

    cleanupContext, cleanupCancel := context.WithCancel(context.Background())

    storage := &InMemoryStorage{
        sessions:        make(map[string]inMemorySessionEntry),
        accountIndex:    newAccountIndex(),
        reservation:     newPlaceReservation(),
        cleanupInterval: cleanupInterval.Value,
        maxSessions:     maxSessions,
        cleanupDone:     make(chan struct{}),
        cleanupCancel:   cleanupCancel,
        clock:           clockInstance,
    }

    go storage.cleanupLoop(cleanupContext)

    return storage
}

/* InMemoryStorage holds the sessions of this process; every door honours its context on entry, under the lock. */
type InMemoryStorage struct {
    maxSessions     bound.Resolved[int]
    earliestExpiry  time.Time
    mutex           sync.RWMutex
    sessions        map[string]inMemorySessionEntry
    accountIndex    *accountIndex
    reservation     *placeReservation
    closed          bool
    cleanupInterval time.Duration
    cleanupDone     chan struct{}
    cleanupCancel   context.CancelFunc
    clock           clockcontract.Clock
}

type inMemorySessionEntry struct {
    data      map[string]any
    expiresAt *time.Time
    admission accountAdmission
}

func (instance *InMemoryStorage) Load(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.LoadOptions) (sessioncontract.LoadResult, error) {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "session.InMemoryStorage.Load"); nil != nilErr {
        return sessioncontract.LoadResult{}, nilErr
    }

    ctx := runtimeInstance.Context()

    now := instance.clock.Now()

    instance.mutex.RLock()

    if true == instance.closed {
        instance.mutex.RUnlock()

        return sessioncontract.LoadResult{}, exception.NewError("session storage is closed", nil, ErrStorageClosed)
    }

    if "" == sessionId {
        instance.mutex.RUnlock()

        return sessioncontract.LoadResult{}, exception.NewError("session id is required in load session", nil, ErrSessionIdRequired)
    }

    if doneErr := ctx.Err(); nil != doneErr {
        instance.mutex.RUnlock()

        return sessioncontract.LoadResult{}, doneErr
    }

    entry, exists := instance.sessions[sessionId]

    if false == exists {
        instance.mutex.RUnlock()
        return sessioncontract.LoadResult{}, nil
    }

    if nil != entry.expiresAt && true == isLapsed(entry.expiresAt, now) {
        instance.mutex.RUnlock()

        instance.mutex.Lock()
        if current, stillExists := instance.sessions[sessionId]; true == stillExists && nil != current.expiresAt && true == isLapsed(current.expiresAt, now) {
            instance.removeLocked(sessionId)
        }
        instance.mutex.Unlock()

        return sessioncontract.LoadResult{}, nil
    }

    result := internal.CopyAnyMap(entry.data)
    instance.mutex.RUnlock()

    return sessioncontract.LoadResult{Values: result, Found: true}, nil
}

func (instance *InMemoryStorage) Save(runtimeInstance containercontract.Runtime, sessionId string, data map[string]any, ttl bound.Duration, options sessioncontract.SaveOptions) error {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "session.InMemoryStorage.Save"); nil != nilErr {
        return nilErr
    }

    ctx := runtimeInstance.Context()

    /* copied before the lock, so a large value does not stall every other session's load */
    copyValue := internal.CopyAnyMap(data)
    now := instance.clock.Now()

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    if true == instance.closed {
        return exception.NewError("session storage is closed", nil, ErrStorageClosed)
    }

    if "" == sessionId {
        return exception.NewError("session id is required in save session", nil, ErrSessionIdRequired)
    }

    expiry, ttlErr := sessioncontract.ResolveTtl(ttl)
    if nil != ttlErr {
        return ttlErr
    }

    if doneErr := ctx.Err(); nil != doneErr {
        return doneErr
    }

    if refusedErr := instance.refuseNewSessionAtCeilingLocked(sessionId); nil != refusedErr {
        return refusedErr
    }

    var expiresAt *time.Time
    if 0 < expiry {
        expiration := now.Add(expiry)
        expiresAt = &expiration
    }

    /* a lapsed entry saved again comes back as a new one, the newest of the account its values carry */
    previous, held := instance.sessions[sessionId]
    admission := previous.admission
    if true == held && nil != previous.expiresAt && true == isLapsed(previous.expiresAt, now) {
        instance.accountIndex.forget(sessionId, admission.account)
        admission = accountAdmission{}
    }

    if "" == admission.account {
        if account := SavedAccount(data); "" != account {
            admission = instance.accountIndex.record(sessionId, account, admission, now.UnixNano())
        }
    }

    instance.reservation.release(sessionId)

    instance.sessions[sessionId] = inMemorySessionEntry{
        data:      copyValue,
        expiresAt: expiresAt,
        admission: admission,
    }

    if nil != expiresAt && (true == instance.earliestExpiry.IsZero() || true == expiresAt.Before(instance.earliestExpiry)) {
        instance.earliestExpiry = *expiresAt
    }

    return nil
}

func (instance *InMemoryStorage) Delete(runtimeInstance containercontract.Runtime, sessionId string, options sessioncontract.DeleteOptions) error {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "session.InMemoryStorage.Delete"); nil != nilErr {
        return nilErr
    }

    ctx := runtimeInstance.Context()

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    if true == instance.closed {
        return exception.NewError("session storage is closed", nil, ErrStorageClosed)
    }

    if "" == sessionId {
        return exception.NewError("session id is required in delete session", nil, ErrSessionIdRequired)
    }

    if doneErr := ctx.Err(); nil != doneErr {
        return doneErr
    }

    if false == instance.maxSessions.Unlimited {
        now := instance.clock.Now()
        if entry, exists := instance.sessions[sessionId]; false == exists {
            instance.reservation.handOn(sessionId, options.ReplacedBy, now)
        } else if nil == entry.expiresAt {
            instance.reservation.reserve(options, time.Time{}, now)
        } else if false == isLapsed(entry.expiresAt, now) {
            instance.reservation.reserve(options, *entry.expiresAt, now)
        }
    }

    instance.removeLocked(sessionId)

    return nil
}

func (instance *InMemoryStorage) Touch(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.TouchOptions) (bool, error) {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "session.InMemoryStorage.Touch"); nil != nilErr {
        return false, nilErr
    }

    ctx := runtimeInstance.Context()
    now := instance.clock.Now()

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    if true == instance.closed {
        return false, exception.NewError("session storage is closed", nil, ErrStorageClosed)
    }

    if "" == sessionId {
        return false, exception.NewError("session id is required in touch session", nil, ErrSessionIdRequired)
    }

    expiry, ttlErr := sessioncontract.ResolveTtl(ttl)
    if nil != ttlErr {
        return false, ttlErr
    }

    interval, intervalErr := sessioncontract.ResolveTouchInterval(options.Interval)
    if nil != intervalErr {
        return false, intervalErr
    }

    if doneErr := ctx.Err(); nil != doneErr {
        return false, doneErr
    }

    entry, exists := instance.sessions[sessionId]
    if false == exists || nil == entry.expiresAt || 0 == expiry || true == isLapsed(entry.expiresAt, now) {
        return false, nil
    }

    if entry.expiresAt.Sub(now) >= expiry-interval {
        return false, nil
    }

    expiration := now.Add(expiry)
    entry.expiresAt = &expiration
    entry.data, _ = TouchedValues(entry.data, ttl, options)
    instance.sessions[sessionId] = entry

    return true, nil
}

func (instance *InMemoryStorage) Shorten(runtimeInstance containercontract.Runtime, sessionId string, ttl bound.Duration, options sessioncontract.ShortenOptions) (bool, error) {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "session.InMemoryStorage.Shorten"); nil != nilErr {
        return false, nilErr
    }

    ctx := runtimeInstance.Context()
    now := instance.clock.Now()

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    if true == instance.closed {
        return false, exception.NewError("session storage is closed", nil, ErrStorageClosed)
    }

    if "" == sessionId {
        return false, exception.NewError("session id is required in shorten session", nil, ErrSessionIdRequired)
    }

    expiry, ttlErr := sessioncontract.ResolveTtl(ttl)
    if nil != ttlErr {
        return false, ttlErr
    }

    if doneErr := ctx.Err(); nil != doneErr {
        return false, doneErr
    }

    entry, exists := instance.sessions[sessionId]
    if false == exists || (nil != entry.expiresAt && true == isLapsed(entry.expiresAt, now)) {
        return false, nil
    }

    shortenedData, recorded := ShortenedValues(entry.data, options)
    entry.data = shortenedData

    expiration := now.Add(expiry)
    if 0 == expiry || (nil != entry.expiresAt && false == expiration.Before(*entry.expiresAt)) {
        if true == recorded {
            instance.sessions[sessionId] = entry
        }

        return recorded, nil
    }

    entry.expiresAt = &expiration
    instance.sessions[sessionId] = entry

    if true == instance.earliestExpiry.IsZero() || true == expiration.Before(instance.earliestExpiry) {
        instance.earliestExpiry = expiration
    }

    return true, nil
}

func (instance *InMemoryStorage) Admit(runtimeInstance containercontract.Runtime, sessionId string, account string, options sessioncontract.AdmitOptions) (sessioncontract.AdmitResult, error) {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "session.InMemoryStorage.Admit"); nil != nilErr {
        return sessioncontract.AdmitResult{}, nilErr
    }

    ctx := runtimeInstance.Context()
    now := instance.clock.Now()

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    if true == instance.closed {
        return sessioncontract.AdmitResult{}, exception.NewError("session storage is closed", nil, ErrStorageClosed)
    }

    keep, admissionErr := refuseAdmission(sessionId, account, options.Limit)
    if nil != admissionErr {
        return sessioncontract.AdmitResult{}, admissionErr
    }

    if doneErr := ctx.Err(); nil != doneErr {
        return sessioncontract.AdmitResult{}, doneErr
    }

    entry, exists := instance.sessions[sessionId]
    if false == exists || (nil != entry.expiresAt && true == isLapsed(entry.expiresAt, now)) {
        return sessioncontract.AdmitResult{}, errSessionNotStoredForAdmission(sessionId)
    }

    admittedData, settled := AdmittedValues(entry.data)
    if account != entry.admission.account || true == settled {
        entry.data = admittedData
        if account != entry.admission.account {
            entry.admission = instance.accountIndex.record(sessionId, account, entry.admission, now.UnixNano())
        }

        instance.sessions[sessionId] = entry
    }

    evictedIds := instance.accountIndex.pastLimit(account, sessionId, keep, func(heldId string) (accountAdmission, bool) {
        held, stillHeld := instance.sessions[heldId]
        if false == stillHeld || (nil != held.expiresAt && true == isLapsed(held.expiresAt, now)) {
            return accountAdmission{}, false
        }

        return held.admission, true
    })

    for _, evictedId := range evictedIds {
        instance.removeLocked(evictedId)
    }

    return evictedResult(evictedIds), nil
}

func (instance *InMemoryStorage) removeLocked(sessionId string) {
    if entry, exists := instance.sessions[sessionId]; true == exists {
        instance.accountIndex.forget(sessionId, entry.admission.account)
    }

    delete(instance.sessions, sessionId)
}

/* Clear removes every session, judging the context as the contract doors do. */
func (instance *InMemoryStorage) Clear(runtimeInstance containercontract.Runtime) error {
    if nilErr := containercontract.RefuseNilRuntime(runtimeInstance, "session.InMemoryStorage.Clear"); nil != nilErr {
        return nilErr
    }

    ctx := runtimeInstance.Context()

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    if true == instance.closed {
        return exception.NewError("session storage is closed", nil, ErrStorageClosed)
    }

    if doneErr := ctx.Err(); nil != doneErr {
        return doneErr
    }

    instance.sessions = make(map[string]inMemorySessionEntry)
    instance.accountIndex = newAccountIndex()
    instance.reservation.clear()

    return nil
}

/* CloseWithContext refuses every later call and waits for the cleanup loop up to the deadline, answering the deadline's error past it; a nil context waits without one. */
func (instance *InMemoryStorage) CloseWithContext(closeContext context.Context) error {
    instance.mutex.Lock()
    instance.closed = true
    instance.mutex.Unlock()

    if nil != instance.cleanupCancel {
        instance.cleanupCancel()
    }

    return awaitCleanupLoop(closeContext, instance.cleanupDone)
}

/* a loop that left in the same instant as the deadline answers nil, since a select between two ready channels picks at random */
func awaitCleanupLoop(closeContext context.Context, cleanupDone <-chan struct{}) error {
    /* a nil context is no deadline, as FileStorage reads it; the loop was cancelled, so the wait is short */
    if nil == closeContext {
        <-cleanupDone

        return nil
    }

    select {
    case <-cleanupDone:
        return nil
    case <-closeContext.Done():
    }

    select {
    case <-cleanupDone:
        return nil
    default:
    }

    return exception.NewError("the in-memory session storage's cleanup loop did not stop before the close deadline", nil, closeContext.Err())
}

func (instance *InMemoryStorage) cleanupLoop(ctx context.Context) {
    defer close(instance.cleanupDone)

    ticker := instance.clock.NewTicker(instance.cleanupInterval)
    defer ticker.Stop()

    for {
        select {
        case <-ticker.Channel():
            instance.cleanupExpired()
        case <-ctx.Done():
            return
        }
    }
}

const sessionCleanupChunkSize = 1024

/* in chunks, releasing the lock between them, so Load is not stalled for a whole-map pass */
func (instance *InMemoryStorage) cleanupExpired() {
    now := instance.clock.Now()

    instance.mutex.RLock()
    sessionIds := make([]string, 0, len(instance.sessions))
    for sessionId := range instance.sessions {
        sessionIds = append(sessionIds, sessionId)
    }
    instance.mutex.RUnlock()

    for start := 0; start < len(sessionIds); start = start + sessionCleanupChunkSize {
        end := start + sessionCleanupChunkSize
        if len(sessionIds) < end {
            end = len(sessionIds)
        }

        instance.mutex.Lock()
        for _, sessionId := range sessionIds[start:end] {
            instance.deleteLapsedLocked(sessionId, now)
        }
        instance.mutex.Unlock()
    }
}

/* sweeps only once an entry can have lapsed, so a flood of refused saves does not walk the whole table each time */
func (instance *InMemoryStorage) refuseNewSessionAtCeilingLocked(sessionId string) error {
    if true == instance.maxSessions.Unlimited || len(instance.sessions)+len(instance.reservation.expiryById) < instance.maxSessions.Value {
        return nil
    }

    if _, exists := instance.sessions[sessionId]; true == exists {
        return nil
    }

    now := instance.clock.Now()
    if true == instance.reservation.holds(sessionId, now) {
        return nil
    }
    if false == instance.earliestExpiry.IsZero() && false == now.Before(instance.earliestExpiry) {
        instance.earliestExpiry = time.Time{}

        for storedSessionId, entry := range instance.sessions {
            if nil == entry.expiresAt {
                continue
            }

            if true == isLapsed(entry.expiresAt, now) {
                instance.removeLocked(storedSessionId)

                continue
            }

            if true == instance.earliestExpiry.IsZero() || true == entry.expiresAt.Before(instance.earliestExpiry) {
                instance.earliestExpiry = *entry.expiresAt
            }
        }
    }

    if len(instance.sessions)+instance.reservation.count(now) < instance.maxSessions.Value {
        return nil
    }

    return exception.NewError(
        "the in-memory session storage is full",
        exceptioncontract.Context{
            "field":       inMemoryStorageMaxSessionsRule.Name,
            "maxSessions": instance.maxSessions.Value,
        },
        exception.MarkInfrastructureFailure(ErrStorageFull),
    )
}

/* read again under the chunk's lock: it may have been saved again since the ids were taken */
func (instance *InMemoryStorage) deleteLapsedLocked(sessionId string, now time.Time) {
    entry, exists := instance.sessions[sessionId]
    if false == exists {
        return
    }

    if nil == entry.expiresAt {
        return
    }

    if true == isLapsed(entry.expiresAt, now) {
        instance.removeLocked(sessionId)
    }
}

/* the expiry instant itself counts as reached, the boundary FileStorage draws */
func isLapsed(expiresAt *time.Time, now time.Time) bool {
    return false == expiresAt.After(now)
}

var _ sessioncontract.Storage = (*InMemoryStorage)(nil)
