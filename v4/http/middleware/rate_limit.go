package middleware

import (
    "container/list"
    "context"
    "fmt"
    "math"
    "net"
    nethttp "net/http"
    "net/netip"
    "sort"
    "strconv"
    "sync"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/clock"
    clockcontract "github.com/precision-soft/melody/v4/clock/contract"
    containercontract "github.com/precision-soft/melody/v4/container/contract"
    "github.com/precision-soft/melody/v4/exception"
    exceptioncontract "github.com/precision-soft/melody/v4/exception/contract"
    "github.com/precision-soft/melody/v4/http"
    httpcontract "github.com/precision-soft/melody/v4/http/contract"
    "github.com/precision-soft/melody/v4/internal"
    "github.com/precision-soft/melody/v4/logging"
)

const defaultMaxRateLimitKeys = 1_000_000

/* LimiterFullTablePolicy is what a full in-process limiter table does for an unseen key. */
type LimiterFullTablePolicy string

const (
    /* LimiterFullTableEvictOldest, the default, gives the slot of the key whose last request is the oldest to an unseen key, spent or not, and never refuses it, so a full table never refuses a newcomer. */
    LimiterFullTableEvictOldest LimiterFullTablePolicy = "evictOldest"

    /* LimiterFullTableKeepSpent never gives up a spent key, refusing an unseen key while every key is spent: for a limiter keyed on a value the client chooses, where an eviction would hand a spent budget back. */
    LimiterFullTableKeepSpent LimiterFullTablePolicy = "keepSpent"
)

/* LimiterConfig is what an in-process limiter declares beside its name, limit and window; every field has a default. The limiter copies it when it is built. */
type LimiterConfig struct {
    /* MaxKeys bounds how many distinct keys the limiter tracks, so a caller varying the key cannot grow the table without bound: 1,000,000 by default, at least 1, unlimited refused. What a full table does for an unseen key is FullTable's. */
    MaxKeys bound.Count

    /* FullTable is the policy of a full table: LimiterFullTableEvictOldest when left out, which evicts the least recently used key whatever its budget; LimiterFullTableKeepSpent is the opt-in that never evicts a key whose budget is spent and refuses an unseen key while every key is spent. Another value is refused naming the field. */
    FullTable LimiterFullTablePolicy

    /* CleanupInterval is how often the limiter forgets the keys idle past their window: 5m by default, at least 1ms, unlimited refused, so an idle key is always forgotten. */
    CleanupInterval bound.Duration

    /* Clock is where the limiter reads the time; nil is the system clock. */
    Clock clockcontract.Clock
}

var limiterMaxKeysRule = bound.Rule[int]{
    Name:    "LimiterConfig.MaxKeys",
    Default: defaultMaxRateLimitKeys,
    Minimum: 1,
}

var limiterCleanupIntervalRule = bound.Rule[time.Duration]{
    Name:    "LimiterConfig.CleanupInterval",
    Default: 5 * time.Minute,
    Minimum: bound.TimeoutMinimum,
}

type limiterSettings struct {
    name            string
    limit           int
    window          time.Duration
    maxKeys         int
    cleanupInterval time.Duration
    clockInstance   clockcontract.Clock
    evictSpent      bool
}

func resolveLimiterConfig(name string, limit int, window time.Duration, config LimiterConfig) limiterSettings {
    refuseMalformedLimiterName(name)
    refuseArgumentBelowMinimum(1 > limit, "limit", name, strconv.Itoa(limit), "1")
    refuseArgumentBelowMinimum(bound.TimeoutMinimum > window, "window", name, window.String(), bound.TimeoutMinimum.String())

    maxKeys, maxKeysErr := bound.Resolve(config.MaxKeys, limiterMaxKeysRule)
    if nil != maxKeysErr {
        exception.Panic(exception.FromError(maxKeysErr))
    }

    cleanupInterval, cleanupIntervalErr := bound.Resolve(config.CleanupInterval, limiterCleanupIntervalRule)
    if nil != cleanupIntervalErr {
        exception.Panic(exception.FromError(cleanupIntervalErr))
    }

    clockInstance, clockErr := clock.ResolveOptionalClock(config.Clock, "rate limiter", "LimiterConfig.Clock")
    if nil != clockErr {
        exception.Panic(exception.FromError(clockErr))
    }

    if "" != config.FullTable && LimiterFullTableKeepSpent != config.FullTable && LimiterFullTableEvictOldest != config.FullTable {
        exception.Panic(exception.NewError(
            "the limiter full table policy is not known",
            exceptioncontract.Context{"field": "LimiterConfig.FullTable", "value": string(config.FullTable), "limiter": name},
            nil,
        ))
    }

    return limiterSettings{
        name:            name,
        limit:           limit,
        window:          window,
        maxKeys:         maxKeys.Value,
        cleanupInterval: cleanupInterval.Value,
        clockInstance:   clockInstance,
        evictSpent:      LimiterFullTableKeepSpent != config.FullTable,
    }
}

func refuseRefundBelowOne(name string, units int) error {
    if 1 <= units {
        return nil
    }

    return exception.NewError(
        httpcontract.ErrRefundUnitsBelowOne.Error(),
        exceptioncontract.Context{"argument": "units", "limiter": name, "value": units, "minimum": 1},
        httpcontract.ErrRefundUnitsBelowOne,
    )
}

func refuseRefundWithoutWindow(name string, options httpcontract.RefundOptions) error {
    if "" != options.Window {
        return nil
    }

    return exception.NewError(
        httpcontract.ErrRefundWindowMissing.Error(),
        exceptioncontract.Context{"field": "RefundOptions.Window", "limiter": name},
        httpcontract.ErrRefundWindowMissing,
    )
}

/* rateLimitWindowAt names a window by the instant it opened, or a sliding mark by its own instant */
func rateLimitWindowAt(instant time.Time) httpcontract.RateLimitWindow {
    return httpcontract.RateLimitWindow(strconv.FormatInt(instant.UnixNano(), 10))
}

const limiterNameMaximumLength = 64

/* the colon is left out so a counter key <name>:<key> splits one way only */
func refuseMalformedLimiterName(name string) {
    wellFormed := 0 < len(name) && limiterNameMaximumLength >= len(name)

    for index := 0; true == wellFormed && index < len(name); index++ {
        character := name[index]
        wellFormed = ('a' <= character && 'z' >= character) ||
            ('A' <= character && 'Z' >= character) ||
            ('0' <= character && '9' >= character) ||
            '.' == character || '_' == character || '-' == character
    }

    if true == wellFormed {
        return
    }

    exception.Panic(
        exception.NewError(
            "the limiter name is malformed",
            exceptioncontract.Context{
                "argument": "name",
                "value":    name,
                "grammar":  "[A-Za-z0-9._-]{1,64}",
            },
            nil,
        ),
    )
}

/* value and minimum are written as bound.Resolve writes them, the value named by its argument */
func refuseArgumentBelowMinimum(isBelow bool, argument string, name string, value string, minimum string) {
    if false == isBelow {
        return
    }

    exception.Panic(
        exception.NewError(
            "the limit is below its minimum",
            exceptioncontract.Context{
                "argument": argument,
                "limiter":  name,
                "value":    value,
                "minimum":  minimum,
            },
            nil,
        ),
    )
}

/* NewFixedWindowLimiter builds a per-process limiter admitting up to twice the limit across a window edge; a security control wants integrations/rueidis.RateLimiter, a limit over every trailing window NewSlidingWindowLimiter. */
func NewFixedWindowLimiter(name string, limit int, window time.Duration, config LimiterConfig) *FixedWindowLimiter {
    settings := resolveLimiterConfig(name, limit, window, config)

    return &FixedWindowLimiter{
        name:            settings.name,
        buckets:         make(map[string]*fixedWindowBucket),
        window:          settings.window,
        capacity:        settings.limit,
        clockInstance:   settings.clockInstance,
        cleanupInterval: settings.cleanupInterval,
        maxKeys:         settings.maxKeys,
        recency:         newKeyRecency(),
        room:            fullTableRoom{evictSpent: settings.evictSpent},
    }
}

type FixedWindowLimiter struct {
    name            string
    mutex           sync.Mutex
    buckets         map[string]*fixedWindowBucket
    window          time.Duration
    capacity        int
    clockInstance   clockcontract.Clock
    cleanupInterval time.Duration
    lastCleanupAt   time.Time
    maxKeys         int
    recency         *keyRecency
    room            fullTableRoom
}

type fixedWindowBucket struct {
    tokens     int
    lastRefill time.Time
}

func (instance *FixedWindowLimiter) Name() string {
    return instance.name
}

func (instance *FixedWindowLimiter) Allow(runtimeInstance containercontract.Runtime, key string, _ httpcontract.AllowOptions) (httpcontract.RateLimitDecision, error) {
    if refusalErr := containercontract.RefuseNilRuntime(runtimeInstance, "middleware.FixedWindowLimiter.Allow"); nil != refusalErr {
        return httpcontract.RateLimitDecision{Limit: instance.capacity}, refusalErr
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    now := instance.clockInstance.Now()

    instance.cleanupIfNeededLocked(now)

    bucket, exists := instance.buckets[key]
    if false == exists {
        if instance.maxKeys <= len(instance.buckets) {
            made, lapsesAt := instance.room.make(instance.recency, len(instance.buckets), now, instance.spentUntilLocked, instance.deleteLocked)
            if false == made {
                return httpcontract.RateLimitDecision{RetryAfter: clampRetryAfter(lapsesAt.Sub(now), instance.window), Limit: instance.capacity}, nil
            }
        }

        bucket = &fixedWindowBucket{
            tokens:     instance.capacity,
            lastRefill: now,
        }
        instance.buckets[key] = bucket
    }

    instance.recency.touch(key)

    /* a fixed window: the allowance is restored whole at the edge, so up to twice the rate can pass across it */
    elapsed := now.Sub(bucket.lastRefill)

    /* a clock stepped back moves the refill instant to now, so a denial never waits past one window */
    if 0 > elapsed {
        bucket.lastRefill = now
        elapsed = 0
    }

    if instance.window <= elapsed {
        bucket.tokens = instance.capacity
        bucket.lastRefill = now
    }

    if 0 < bucket.tokens {
        bucket.tokens--

        return httpcontract.RateLimitDecision{Allowed: true, Remaining: bucket.tokens, Limit: instance.capacity, Window: rateLimitWindowAt(bucket.lastRefill)}, nil
    }

    return httpcontract.RateLimitDecision{RetryAfter: clampRetryAfter(instance.window-elapsed, instance.window), Limit: instance.capacity}, nil
}

func (instance *FixedWindowLimiter) Reset(runtimeInstance containercontract.Runtime, key string) error {
    if refusalErr := containercontract.RefuseNilRuntime(runtimeInstance, "middleware.FixedWindowLimiter.Reset"); nil != refusalErr {
        return refusalErr
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.deleteLocked(key)
    /* the freed place may go to a key that is not spent, which the full table's remembered lapse does not know of */
    instance.room.forgetSpent()

    return nil
}

/* Refund puts back up to units tokens the key took in the window options.Window names, never past the capacity; a key not held, or whose current window is another or has lapsed, is left as it is. */
func (instance *FixedWindowLimiter) Refund(runtimeInstance containercontract.Runtime, key string, units int, options httpcontract.RefundOptions) error {
    if refusalErr := containercontract.RefuseNilRuntime(runtimeInstance, "middleware.FixedWindowLimiter.Refund"); nil != refusalErr {
        return refusalErr
    }

    if refusalErr := refuseRefundBelowOne(instance.name, units); nil != refusalErr {
        return refusalErr
    }

    if refusalErr := refuseRefundWithoutWindow(instance.name, options); nil != refusalErr {
        return refusalErr
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    bucket, exists := instance.buckets[key]
    if false == exists {
        return nil
    }

    elapsed := instance.clockInstance.Now().Sub(bucket.lastRefill)
    if 0 > elapsed || instance.window <= elapsed || rateLimitWindowAt(bucket.lastRefill) != options.Window {
        return nil
    }

    bucket.tokens = min(instance.capacity, bucket.tokens+min(units, instance.capacity))
    instance.room.forgetSpent()

    return nil
}

/* a bucket is spent while it holds no token inside its window, until its refill */
func (instance *FixedWindowLimiter) spentUntilLocked(key string, now time.Time) (time.Time, bool) {
    bucket, exists := instance.buckets[key]
    if false == exists || 0 < bucket.tokens {
        return time.Time{}, false
    }

    refillAt := bucket.lastRefill.Add(instance.window)

    return refillAt, true == refillAt.After(now)
}

func (instance *FixedWindowLimiter) deleteLocked(key string) {
    delete(instance.buckets, key)

    instance.recency.forget(key)
}

func (instance *FixedWindowLimiter) cleanupIfNeededLocked(now time.Time) {
    if true == instance.lastCleanupAt.IsZero() {
        instance.lastCleanupAt = now
        return
    }

    if instance.cleanupInterval > now.Sub(instance.lastCleanupAt) {
        return
    }

    instance.pruneIdleLocked(now)

    instance.lastCleanupAt = now
}

/* the walk starts at the least recently requested key and stops at the first one still live, so a table of a million keys is not walked whole under the lock; an idle key a full table moved forward is given up by the full table or a later walk */
func (instance *FixedWindowLimiter) pruneIdleLocked(now time.Time) {
    idleThreshold := idlePruneThreshold(instance.window)

    for {
        key, found := instance.recency.oldest()
        if false == found {
            return
        }

        if bucket, held := instance.buckets[key]; true == held && idleThreshold >= now.Sub(bucket.lastRefill) {
            return
        }

        instance.deleteLocked(key)
    }
}

/* idlePruneThreshold is twice the window, saturating at the top of the duration range so the doubling cannot wrap negative. */
func idlePruneThreshold(window time.Duration) time.Duration {
    if window > math.MaxInt64/2 {
        return math.MaxInt64
    }

    return window * 2
}

var _ httpcontract.RateLimiter = (*FixedWindowLimiter)(nil)

/* NewSlidingWindowLimiter holds its timestamps in this process only, as NewFixedWindowLimiter holds its counters. Where the limit is a security control, use the distributed drop-in in integrations/rueidis. */
func NewSlidingWindowLimiter(name string, limit int, window time.Duration, config LimiterConfig) *SlidingWindowLimiter {
    settings := resolveLimiterConfig(name, limit, window, config)

    return &SlidingWindowLimiter{
        name:            settings.name,
        windows:         make(map[string]*slidingWindow),
        limit:           settings.limit,
        window:          settings.window,
        clockInstance:   settings.clockInstance,
        cleanupInterval: settings.cleanupInterval,
        maxKeys:         settings.maxKeys,
        recency:         newKeyRecency(),
        room:            fullTableRoom{evictSpent: settings.evictSpent},
    }
}

type SlidingWindowLimiter struct {
    name            string
    mutex           sync.Mutex
    windows         map[string]*slidingWindow
    limit           int
    window          time.Duration
    clockInstance   clockcontract.Clock
    cleanupInterval time.Duration
    lastCleanupAt   time.Time
    maxKeys         int
    recency         *keyRecency
    room            fullTableRoom
}

type slidingWindow struct {
    requests []time.Time
}

func (instance *SlidingWindowLimiter) Name() string {
    return instance.name
}

func (instance *SlidingWindowLimiter) Allow(runtimeInstance containercontract.Runtime, key string, _ httpcontract.AllowOptions) (httpcontract.RateLimitDecision, error) {
    if refusalErr := containercontract.RefuseNilRuntime(runtimeInstance, "middleware.SlidingWindowLimiter.Allow"); nil != refusalErr {
        return httpcontract.RateLimitDecision{Limit: instance.limit}, refusalErr
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    now := instance.clockInstance.Now()

    instance.cleanupIfNeededLocked(now)

    windowStart := now.Add(-instance.window)

    window, exists := instance.windows[key]
    if false == exists {
        if instance.maxKeys <= len(instance.windows) {
            made, lapsesAt := instance.room.make(instance.recency, len(instance.windows), now, instance.spentUntilLocked, instance.deleteLocked)
            if false == made {
                return httpcontract.RateLimitDecision{RetryAfter: clampRetryAfter(lapsesAt.Sub(now), instance.window), Limit: instance.limit}, nil
            }
        }

        window = &slidingWindow{
            requests: make([]time.Time, 0),
        }
        instance.windows[key] = window
    }

    instance.recency.touch(key)

    /* the instant is clamped to the last mark so a clock stepped back keeps the order the search needs */
    liveFrom := sort.Search(
        len(window.requests),
        func(index int) bool {
            return window.requests[index].After(windowStart)
        },
    )

    if 0 < liveFrom {
        window.requests = window.requests[liveFrom:]
    }

    if instance.limit <= len(window.requests) {
        /* the oldest mark may be the clamped later instant of a clock stepped back */
        return httpcontract.RateLimitDecision{RetryAfter: clampRetryAfter(window.requests[0].Add(instance.window).Sub(now), instance.window), Limit: instance.limit}, nil
    }

    recordedAt := now
    if 0 < len(window.requests) {
        lastMark := window.requests[len(window.requests)-1]
        if true == lastMark.After(recordedAt) {
            recordedAt = lastMark
        }
    }

    window.requests = append(window.requests, recordedAt)

    return httpcontract.RateLimitDecision{Allowed: true, Remaining: instance.limit - len(window.requests), Limit: instance.limit, Window: rateLimitWindowAt(recordedAt)}, nil
}

func (instance *SlidingWindowLimiter) Reset(runtimeInstance containercontract.Runtime, key string) error {
    if refusalErr := containercontract.RefuseNilRuntime(runtimeInstance, "middleware.SlidingWindowLimiter.Reset"); nil != refusalErr {
        return refusalErr
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    instance.deleteLocked(key)
    /* the freed place may go to a key that is not spent, which the full table's remembered lapse does not know of */
    instance.room.forgetSpent()

    return nil
}

/* Refund drops up to units of the key's most recent marks inside its window, the ones the caller's own calls left, while the mark options.Window names is still inside it; a key not held, or whose named mark slid out, is left as it is. */
func (instance *SlidingWindowLimiter) Refund(runtimeInstance containercontract.Runtime, key string, units int, options httpcontract.RefundOptions) error {
    if refusalErr := containercontract.RefuseNilRuntime(runtimeInstance, "middleware.SlidingWindowLimiter.Refund"); nil != refusalErr {
        return refusalErr
    }

    if refusalErr := refuseRefundBelowOne(instance.name, units); nil != refusalErr {
        return refusalErr
    }

    if refusalErr := refuseRefundWithoutWindow(instance.name, options); nil != refusalErr {
        return refusalErr
    }

    instance.mutex.Lock()
    defer instance.mutex.Unlock()

    window, exists := instance.windows[key]
    if false == exists {
        return nil
    }

    windowStart := instance.clockInstance.Now().Add(-instance.window)
    liveFrom := sort.Search(
        len(window.requests),
        func(index int) bool {
            return window.requests[index].After(windowStart)
        },
    )

    markedAt, parseErr := strconv.ParseInt(string(options.Window), 10, 64)
    if nil != parseErr || false == time.Unix(0, markedAt).After(windowStart) {
        return nil
    }

    refunded := min(units, len(window.requests)-liveFrom)
    window.requests = window.requests[:len(window.requests)-refunded]
    if 0 < refunded {
        instance.room.forgetSpent()
    }

    return nil
}

/* a window is spent while it holds limit marks after its start, until the mark that would let one more in leaves it */
func (instance *SlidingWindowLimiter) spentUntilLocked(key string, now time.Time) (time.Time, bool) {
    window, exists := instance.windows[key]
    if false == exists {
        return time.Time{}, false
    }

    windowStart := now.Add(-instance.window)
    liveFrom := sort.Search(
        len(window.requests),
        func(index int) bool {
            return window.requests[index].After(windowStart)
        },
    )

    live := len(window.requests) - liveFrom
    if instance.limit > live {
        return time.Time{}, false
    }

    return window.requests[len(window.requests)-instance.limit].Add(instance.window), true
}

func (instance *SlidingWindowLimiter) deleteLocked(key string) {
    delete(instance.windows, key)

    instance.recency.forget(key)
}

func (instance *SlidingWindowLimiter) cleanupIfNeededLocked(now time.Time) {
    if true == instance.lastCleanupAt.IsZero() {
        instance.lastCleanupAt = now
        return
    }

    if instance.cleanupInterval > now.Sub(instance.lastCleanupAt) {
        return
    }

    instance.pruneIdleLocked(now)

    instance.lastCleanupAt = now
}

/* the walk starts at the least recently requested key and stops at the first one still live, as the fixed window's does */
func (instance *SlidingWindowLimiter) pruneIdleLocked(now time.Time) {
    idleThreshold := idlePruneThreshold(instance.window)

    for {
        key, found := instance.recency.oldest()
        if false == found {
            return
        }

        if window, held := instance.windows[key]; true == held && 0 < len(window.requests) && idleThreshold >= now.Sub(window.requests[len(window.requests)-1]) {
            return
        }

        instance.deleteLocked(key)
    }
}

var _ httpcontract.RateLimiter = (*SlidingWindowLimiter)(nil)

/* fullTableRoom makes room in a full table for an unseen key under the limiter's LimiterFullTablePolicy */
type fullTableRoom struct {
    evictSpent bool

    /* every key was found spent: until the first of them lapses an unseen key is refused without a walk, so a flood of unseen keys walks the table once per lapse, not once per request */
    spentUntil time.Time
}

/* spent keys move to the front, so a later walk meets the unspent keys first */
func (instance *fullTableRoom) make(
    recency *keyRecency,
    held int,
    now time.Time,
    spentUntil func(key string, now time.Time) (time.Time, bool),
    deleteKey func(key string),
) (bool, time.Time) {
    if true == instance.evictSpent {
        oldestKey, found := recency.oldest()
        if true == found {
            deleteKey(oldestKey)
        }

        return true, time.Time{}
    }

    if true == now.Before(instance.spentUntil) {
        return false, instance.spentUntil
    }

    earliestLapse := time.Time{}
    for range held {
        oldestKey, found := recency.oldest()
        if false == found {
            return true, time.Time{}
        }

        lapsesAt, spent := spentUntil(oldestKey, now)
        if false == spent {
            deleteKey(oldestKey)

            return true, time.Time{}
        }

        if true == earliestLapse.IsZero() || true == lapsesAt.Before(earliestLapse) {
            earliestLapse = lapsesAt
        }

        recency.touch(oldestKey)
    }

    instance.spentUntil = earliestLapse

    return false, earliestLapse
}

/* forgetSpent drops the lapse a full table was found spent until, once a refund may have unspent a key before it */
func (instance *fullTableRoom) forgetSpent() {
    instance.spentUntil = time.Time{}
}

/* keyRecency orders a limiter's keys by their last request, the most recent in front, so a full table gives up the key used longest ago without a walk of the map */
type keyRecency struct {
    order    *list.List
    elements map[string]*list.Element
}

func newKeyRecency() *keyRecency {
    return &keyRecency{
        order:    list.New(),
        elements: make(map[string]*list.Element),
    }
}

func (instance *keyRecency) touch(key string) {
    if element, held := instance.elements[key]; true == held {
        instance.order.MoveToFront(element)

        return
    }

    instance.elements[key] = instance.order.PushFront(key)
}

func (instance *keyRecency) forget(key string) {
    element, held := instance.elements[key]
    if false == held {
        return
    }

    instance.order.Remove(element)
    delete(instance.elements, key)
}

func (instance *keyRecency) oldest() (string, bool) {
    element := instance.order.Back()
    if nil == element {
        return "", false
    }

    return element.Value.(string), true
}

type KeyExtractor = func(httpcontract.Request) string

/* OnLimitExceeded answers a request the limiter denied, handed the decision; a response it answers without a Retry-After header is served with the decision's. */
type OnLimitExceeded = func(request httpcontract.Request, decision httpcontract.RateLimitDecision) (httpcontract.Response, error)

type ClientIpResolver = func(httpcontract.Request) string

func DefaultClientIp(request httpcontract.Request) string {
    host, _, splitErr := net.SplitHostPort(request.HttpRequest().RemoteAddr)
    if nil != splitErr {
        return request.HttpRequest().RemoteAddr
    }

    return host
}

/* RateLimitConfig is what the rate-limit middleware and the request listener declare beside the limiter they take; each door reads it once, when it is built, so a write after that reaches neither. The zero value is the default. */
type RateLimitConfig struct {
    /* KeyExtractor names the budget a request is charged to; nil charges the client address, read through ClientIpResolver. */
    KeyExtractor KeyExtractor

    /* OnLimitExceeded answers a request over budget; nil answers 429 through the framework's exception, with the decision's Retry-After. */
    OnLimitExceeded OnLimitExceeded

    /* ClientIpResolver reads the client address the default key charges, an IPv6 one on its /64; nil reads the direct peer, so behind a reverse proxy every client shares the proxy's budget: pass NewForwardedClientIpResolver with a policy trusting only the proxies, or KernelAttestedClientIp to follow the kernel's. */
    ClientIpResolver ClientIpResolver
}

type rateLimitSettings struct {
    limiter         httpcontract.RateLimiter
    keyExtractor    KeyExtractor
    onLimitExceeded OnLimitExceeded
}

func resolveRateLimitConfig(limiter httpcontract.RateLimiter, config RateLimitConfig, refusalMessage string, door string) rateLimitSettings {
    if true == exception.IsNil(limiter) {
        exception.Panic(
            exception.NewError(
                refusalMessage,
                exceptioncontract.Context{
                    "argument": "limiter",
                    "door":     door,
                },
                nil,
            ),
        )
    }

    keyExtractor := config.KeyExtractor
    if nil == keyExtractor {
        clientIpResolver := config.ClientIpResolver
        keyExtractor = func(request httpcontract.Request) string {
            return clientIpKey(clientIpResolver, request)
        }
    }

    onLimitExceeded := config.OnLimitExceeded
    if nil == onLimitExceeded {
        onLimitExceeded = defaultOnLimitExceeded
    }

    return rateLimitSettings{
        limiter:         limiter,
        keyExtractor:    keyExtractor,
        onLimitExceeded: onLimitExceeded,
    }
}

/* clientIpKey answers the client key the limiter counts under: the resolved address, with an IPv6 address aggregated to its /64 by clientIpRateLimitKey */
func clientIpKey(clientIpResolver ClientIpResolver, request httpcontract.Request) string {
    if nil != clientIpResolver {
        return clientIpRateLimitKey(clientIpResolver(request))
    }

    return clientIpRateLimitKey(DefaultClientIp(request))
}

/* an IPv6 address keys on its /64: keyed on the /128, one host rotates through 2^64 addresses and fills the key table */
func clientIpRateLimitKey(clientIp string) string {
    address, parseErr := netip.ParseAddr(clientIp)
    if nil != parseErr {
        return clientIp
    }

    address = address.WithZone("").Unmap()
    if true == address.Is4() {
        return address.String()
    }

    return netip.PrefixFrom(address, 64).Masked().String()
}

/* RateLimitMiddleware meters the handler path; a nil or typed-nil limiter is refused, and the configuration is read when the middleware is built. */
func RateLimitMiddleware(limiter httpcontract.RateLimiter, config RateLimitConfig) httpcontract.Middleware {
    /* a typed-nil limiter is refused at boot by name, not dereferenced per request */
    settings := resolveRateLimitConfig(limiter, config, "limiter is required for rate limit middleware", "RateLimitMiddleware")

    return func(next httpcontract.Handler) httpcontract.Handler {
        return func(runtimeInstance containercontract.Runtime, writer nethttp.ResponseWriter, request httpcontract.Request) (httpcontract.Response, error) {
            decision, unavailableErr := allowRequestUnderLimit(settings, runtimeInstance, request)

            /* a denial from a store that could not answer is the limiter's outage, not the client's budget: it is answered 503 with Retry-After and the limit handler is not called */
            if nil != unavailableErr {
                return nil, unavailableErr
            }

            if false == decision.Allowed {
                response, limitErr := settings.onLimitExceeded(request, decision)
                /* a typed-nil error is no error, as the listener door reads it */
                if false == exception.IsNil(limitErr) {
                    return response, withDecisionRetryAfterError(limitErr, decision)
                }

                /* a limit handler that answered neither response nor error still refused the request, as the listener door reads it */
                if true == exception.IsNil(response) {
                    response = http.JsonErrorResponse(nethttp.StatusTooManyRequests, "too many requests")
                }

                return withDecisionRetryAfter(response, decision), nil
            }

            return next(runtimeInstance, writer, request)
        }
    }
}

/* QuickLimitConfig is what the two address-keyed quick doors declare beside their budget. */
type QuickLimitConfig struct {
    /* ClientIpResolver reads the address the budget is charged to, an IPv6 one on its /64; nil reads the direct peer, so behind a reverse proxy every client shares the proxy's budget: pass NewForwardedClientIpResolver with a policy trusting only the proxies, or KernelAttestedClientIp to follow the kernel's. */
    ClientIpResolver ClientIpResolver

    /* Window is the span the budget is counted over: 1m by default, at least 1ms, unlimited refused. */
    Window bound.Duration

    /* Limiter is the table bound, the cleanup interval and the clock of the limiter the door builds, each with its LimiterConfig default. */
    Limiter LimiterConfig
}

/* UserLimitConfig is what the user-keyed quick door declares beside its budget and user id callback. */
type UserLimitConfig struct {
    /* ClientIpResolver reads the address an anonymous request is charged to, as QuickLimitConfig.ClientIpResolver does. */
    ClientIpResolver ClientIpResolver

    /* Window is the span the budget is counted over: 1m by default, at least 1ms, unlimited refused. */
    Window bound.Duration

    /* Limiter is the table bound, the cleanup interval and the clock of the limiter the door builds, each with its LimiterConfig default. */
    Limiter LimiterConfig
}

var quickLimitWindowRule = bound.Rule[time.Duration]{
    Name:    "QuickLimitConfig.Window",
    Default: time.Minute,
    Minimum: bound.TimeoutMinimum,
}

var userLimitWindowRule = bound.Rule[time.Duration]{
    Name:    "UserLimitConfig.Window",
    Default: time.Minute,
    Minimum: bound.TimeoutMinimum,
}

func resolveQuickLimitWindow(window bound.Duration, rule bound.Rule[time.Duration]) time.Duration {
    resolved, resolveErr := bound.Resolve(window, rule)
    if nil != resolveErr {
        exception.Panic(exception.FromError(resolveErr))
    }

    return resolved.Value
}

/* SimpleRateLimit charges each client address a fixed-window budget of limit requests per QuickLimitConfig.Window, at least 1, refused below naming the argument. */
func SimpleRateLimit(limit int, config QuickLimitConfig) httpcontract.Middleware {
    window := resolveQuickLimitWindow(config.Window, quickLimitWindowRule)

    return RateLimitMiddleware(NewFixedWindowLimiter("simple", limit, window, config.Limiter), RateLimitConfig{
        ClientIpResolver: config.ClientIpResolver,
    })
}

/* IpRateLimit charges each client address a sliding-window budget of limit requests per QuickLimitConfig.Window, at least 1, refused below naming the argument. */
func IpRateLimit(limit int, config QuickLimitConfig) httpcontract.Middleware {
    window := resolveQuickLimitWindow(config.Window, quickLimitWindowRule)

    return RateLimitMiddleware(NewSlidingWindowLimiter("ip", limit, window, config.Limiter), RateLimitConfig{
        ClientIpResolver: config.ClientIpResolver,
    })
}

/* UserRateLimit charges each user userId reads a sliding-window budget of limit requests per UserLimitConfig.Window, under the key "user:<id>"; a request with an empty id is charged to its client address, and a budget below 1 or a nil userId is refused naming the argument. */
func UserRateLimit(limit int, userId KeyExtractor, config UserLimitConfig) httpcontract.Middleware {
    window := resolveQuickLimitWindow(config.Window, userLimitWindowRule)

    if nil == userId {
        exception.Panic(
            exception.NewError(
                "get user id callback is required for user rate limit middleware",
                exceptioncontract.Context{
                    "argument": "userId",
                },
                nil,
            ),
        )
    }

    getUserId := userId
    clientIpResolver := config.ClientIpResolver

    return RateLimitMiddleware(NewSlidingWindowLimiter("user", limit, window, config.Limiter), RateLimitConfig{
        KeyExtractor: func(request httpcontract.Request) string {
            userId := getUserId(request)

            if "" == userId {
                return clientIpKey(clientIpResolver, request)
            }

            return fmt.Sprintf("user:%s", userId)
        },
        ClientIpResolver: clientIpResolver,
    })
}

func defaultOnLimitExceeded(request httpcontract.Request, decision httpcontract.RateLimitDecision) (httpcontract.Response, error) {
    return nil, exception.NewHttpError(
        nethttp.StatusTooManyRequests,
        exception.HttpErrorConfig{
            Message:    "rate limit exceeded",
            RetryAfter: max(decision.RetryAfter, 0),
        },
    )
}

func clampRetryAfter(retryAfter time.Duration, window time.Duration) time.Duration {
    if 0 > retryAfter {
        return 0
    }

    if window < retryAfter {
        return window
    }

    return retryAfter
}

func withDecisionRetryAfter(response httpcontract.Response, decision httpcontract.RateLimitDecision) httpcontract.Response {
    if "" == response.Headers().Get("Retry-After") {
        http.SetRetryAfter(response, decision.RetryAfter)
    }

    return response
}

/* matched on the error itself: an error answered unavailable is the mark wrapping the exception, never the exception */
func withDecisionRetryAfterError(limitErr error, decision httpcontract.RateLimitDecision) error {
    httpException, isHttpException := limitErr.(*exception.HttpException)
    if false == isHttpException || nil == httpException || 0 != httpException.RetryAfter() || 0 >= decision.RetryAfter {
        return limitErr
    }

    rebuilt := exception.NewHttpError(
        httpException.StatusCode(),
        exception.HttpErrorConfig{
            Code:       httpException.Code(),
            Key:        httpException.Key(),
            Message:    httpException.Message(),
            Parameters: httpException.Parameters(),
            Cause:      httpException.CauseErr(),
            RetryAfter: decision.RetryAfter,
        },
    )
    rebuilt.SetContext(httpException.Context())

    if true == httpException.AlreadyLogged() {
        rebuilt.MarkAsLogged()
    }

    return rebuilt
}

/* an unmarked error beside a denial stays a 429; one answered as unavailable is returned marked logged once recorded */
func allowRequestUnderLimit(settings rateLimitSettings, runtimeInstance containercontract.Runtime, request httpcontract.Request) (httpcontract.RateLimitDecision, error) {
    key := settings.keyExtractor(request)

    decision, allowErr := settings.limiter.Allow(runtimeInstance, key, httpcontract.AllowOptions{})
    if nil != allowErr && false == exception.IsAlreadyLogged(allowErr) {
        logger := logging.LoggerFromRuntime(runtimeInstance)
        if nil != logger {
            recordContext := exception.LogContext(allowErr, exception.LogContextOptions{Extra: exceptioncontract.Context{"keyDigest": internal.DiagnosticIdentifierDigest(key), "keyBytes": len(key)}})

            if true == exception.ChainIs(allowErr, context.Canceled) || nil != runtimeInstance.Context().Err() {
                logger.Warning("rate limiter call ended by the caller", recordContext)
            } else {
                logger.Error("rate limiter store failure", recordContext)
            }

            allowErr = exception.MarkLogged(allowErr)
        }
    }

    if false == decision.Allowed && true == exception.AnswersUnavailable(allowErr) {
        return decision, allowErr
    }

    return decision, nil
}
